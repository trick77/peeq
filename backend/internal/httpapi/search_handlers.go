package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/trick77/peeq/internal/rag"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"
)

// RagStore is the slice of rag.Store the handlers use — declared here at the
// consumer, following DownloadsRunner, PlaybackStore and ShareLinkStore.
// *rag.Store satisfies it. Unlike those two this is a genuine subset: the store
// also owns the chunk write/delete path, which the summarize worker drives and
// no handler touches.
//
// HasChunks is the one method here that is not the search endpoint's: the
// ignore handler asks it whether deleting a video row would take a search
// index with it. It reads, like the rest.
//
// Note this does NOT let httpapi drop its rag import. rag.Hit is the return
// type, and the query builders (rag.ParseFTSQuery, rag.BuildFTSQueries) are
// package-level FUNCTIONS the handler calls directly — an interface cannot
// capture either. The gain here is testability: the
// search endpoint's degraded-path branches can now be driven by a fake instead
// of by a real sqlite-vec store.
//
// Same typed-nil caveat as the other two: the handler nil-checks the INTERFACE,
// so a (*rag.Store)(nil) placed in it would panic rather than return the
// documented 503.
type RagStore interface {
	SearchFTS(ctx context.Context, match string, n int) ([]rag.Hit, error)
	// The *Filtered pair narrows retrieval to the videos a question named — a
	// channel, "unwatched", a date. Both take rag.Filter{} to mean the whole
	// library.
	SearchFTSFiltered(ctx context.Context, match string, n int, f rag.Filter) ([]rag.Hit, error)
	RetrieveWithinFiltered(ctx context.Context, queryEmbedding []float32, k int, maxDistance float64, f rag.Filter) ([]rag.Hit, error)
	// CountVideos answers an inventory question in SQL rather than leaving the
	// model to estimate it from the excerpts it happened to be shown.
	CountVideos(ctx context.Context, f rag.Filter) (rag.LibraryCount, error)
	HasChunks(ctx context.Context, videoID string) (bool, error)
	// ChunkStats backs the player's Search index card: what the index actually
	// holds for one video, as opposed to HasChunks' yes/no.
	ChunkStats(ctx context.Context, videoID string) ([]rag.KindCount, error)
}

// queryVectors memoizes one question's embedding across the retrieval passes a
// single request may make. Embedding is the one network call in retrieval, and
// it depends on the question alone — not on which videos are being searched — so
// a relaxation pass that widens the filter has nothing to re-embed. err is
// carried too: a failed embed must degrade to FTS-only on both passes rather
// than being retried once per pass.
type queryVectors struct {
	done bool
	vecs [][]float32
	err  error
}

// searchMatch is one hit within a search result's video, in the shape the
// frontend player uses to jump to a timestamp.
//
// Snippet carries rag.HighlightStart/End around matched terms when the hit came
// from the keyword lane; the UI splits on those and renders <mark>.
type searchMatch struct {
	StartSeconds int     `json:"start_seconds"`
	Snippet      string  `json:"snippet"`
	Distance     float64 `json:"distance"`
	Kind         string  `json:"kind"`
}

// searchResult groups every retrieved chunk for a single video, in
// best-distance order (the order its first/closest chunk was seen in).
type searchResult struct {
	Video   videoDTO      `json:"video"`
	Matches []searchMatch `json:"matches"`
}

// admits reports whether a hit is a different moment from the ones already
// taken for this video, so the same seconds are not shown twice under two chunk
// kinds. Hits arrive best-first, so the one already kept is the better-ranked
// rendering of that moment.
//
// A summary hit is exempt: it describes the whole video rather than a point in
// it, carries no timestamp, and is badged differently — suppressing it because
// some transcript hit landed near 0s would drop genuinely distinct information.
// An in-depth hit is exempt outright, in both directions (rag.IsAnalysis): it
// is the analysis of a point, not a repeat of the transcript at its stamp, and
// each section is a distinct point.
func (r *searchResult) admits(h rag.Hit) bool {
	if h.Kind == rag.KindInDepth {
		return true
	}
	if h.Kind == rag.KindSummary {
		for _, m := range r.Matches {
			if m.Kind == rag.KindSummary {
				return false
			}
		}
		return true
	}
	for _, m := range r.Matches {
		if rag.IsAnalysis(m.Kind) {
			continue
		}
		if abs(m.StartSeconds-h.StartSeconds) < minMomentGapSeconds {
			return false
		}
	}
	return true
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// Search modes. They differ in what they retrieve with, not in what they
// retrieve from — both read the same chunks.
//
// Find is a literal full-text search: FTS5 only, operators honoured, bm25
// ranking, no embedding request and no model call. It is instant and free, and
// it can genuinely return nothing, which is the correct answer when the words
// aren't there.
//
// Ask is the semantic mode: vector KNN with a distance bound, plus the keyword
// lane as recall support, fused with the keyword lane weighted higher.
const (
	searchModeFind = "find"
	searchModeAsk  = "ask"
)

// These four bound the SEARCH response. Ask mode no longer renders through it —
// the Ask view draws its moments from the answer's citations (see
// handleAnswer) — so in practice they now shape Find, plus any client calling
// /api/search?mode=ask directly.
//
// Note what defaultSearchK is and is not: a ceiling, never a target. A query
// with six good chunks must return six moments. Padding it to twenty is the
// bug the lane bounds in rag/hybrid.go exist to prevent.
const (
	// defaultSearchK caps how many moments the response carries, counted after
	// the per-video cap below rather than before it — capping the candidate
	// list instead would let one chatty video consume the whole budget and hide
	// every other video that mentioned the topic, which is the very thing
	// maxMatchesPerVideo exists to prevent.
	defaultSearchK = 20
	// searchCandidates is how many rows the KEYWORD lane retrieves, and how deep
	// the fused list runs. It has to sit well above defaultSearchK for the
	// spread to have anything to work with: 200 chunks from one video still
	// leave room for other videos below them.
	searchCandidates = 200
	// semanticCandidates is the vector lane's own, much shallower depth. The two
	// lanes degrade differently with depth: an FTS row at position 150 still
	// literally contains the searched terms, while a KNN row at position 150 is
	// noise by construction — "nearest" is relative, so the tail of a KNN result
	// is whatever was least distant among the irrelevant. Handing the vector
	// lane the keyword lane's depth gave that tail 160 chances to place into a
	// twenty-slot response.
	semanticCandidates = 40
	// maxMatchesPerVideo caps how many moments one video contributes, so a
	// long video cannot crowd out the rest of the library.
	maxMatchesPerVideo = 4
	// singleVideoMatches is the cap for an MCP search scoped to one video:
	// there is no rest of the library to crowd out, and "what else does it
	// say about X" wants the video's moments, not its first four.
	singleVideoMatches = 12
	// minMomentGapSeconds is how far apart two moments from the same video must
	// be to count as different moments.
	//
	// A chapter chunk contains the transcript of its own span, so the same
	// sentence is indexed twice: once in a ~600-token transcript window and
	// again inside the chapter covering it. Both match the same query, and
	// without this a video's four slots fill with near-duplicate pairs — two
	// renderings of one moment, crowding out the genuinely different places the
	// topic came up.
	minMomentGapSeconds = 30
	// keywordVideoTarget is how many DISTINCT VIDEOS the keyword lane has to offer
	// before the Ask ladder stops relaxing. See retrieveAsk: the ladder used to
	// stop at the first rung returning any row at all, which let a rung matching
	// one chunk in one video pass for an answered query and kept the recall floor
	// from ever running.
	//
	// It IS what the answer's breadth pass can spend (eight) — below that the lane
	// cannot fill the evidence set even if every video it found were used — so it
	// is spelled as that constant rather than as another 8 that would silently stop
	// meaning the same thing the moment the breadth pass is retuned.
	keywordVideoTarget = answerBreadthSources
)

// ladderVideoTarget is how many distinct videos stop the keyword ladder:
// keywordVideoTarget, or the number of videos a filter scopes to when that is
// fewer. A search inside one video can never offer eight, so without this it
// ran every rung down to the OR floor (which, the filter never filling its
// LIMIT, walks every match) and padded the video's moments with one-word
// floor hits. Only the MCP single-video search sets VideoIDs; Ask and the
// Search page never do, so they keep keywordVideoTarget.
func ladderVideoTarget(f rag.Filter) int {
	if n := len(f.VideoIDs); n > 0 {
		return min(n, keywordVideoTarget)
	}
	return keywordVideoTarget
}

// handleSearch answers GET /api/search?q=&k=&mode=: blank q short-circuits to
// an empty result set without ever calling the embedder (cheap, and avoids
// spending an embed call on a no-op query).
//
// mode selects the retrieval strategy — "find" (default) is FTS5 only, "ask"
// adds distance-bounded vector search. Results are grouped by video either way,
// so both modes render through one component.
func (s *server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	mode := searchModeFind
	if r.URL.Query().Get("mode") == searchModeAsk {
		mode = searchModeAsk
	}
	if q == "" {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"results": []any{}, "mode": mode})
		return
	}
	// FTS lives in the rag store and needs no external service; it is the
	// floor. The embedder (semantic) is optional and best-effort.
	if s.rag == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "search is not configured")
		return
	}

	k := defaultSearchK
	if raw := r.URL.Query().Get("k"); raw != "" {
		// Clamped to what retrieval can return at all: k sized a slice below
		// before it was bounded, and a caller could ask for gigabytes.
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			k = min(n, searchCandidates)
		}
	}

	var hits []rag.Hit
	if mode == searchModeAsk {
		hits = s.retrieveAsk(r.Context(), q)
	} else {
		hits = s.retrieveFind(r.Context(), q)
	}

	// One read for every video the hits name, instead of one per distinct video
	// inside the loop. Retrieval returns at most searchCandidates hits, and
	// GetMany drops the duplicates.
	videosByID, err := s.videos.GetMany(idsOf(hits, func(h rag.Hit) string { return h.VideoID }))
	if err != nil {
		httpx.ServerError(w, r, err, "search failed")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{"results": groupHits(hits, videosByID, 0, k, maxMatchesPerVideo), "mode": mode})
}

// groupHits groups ranked hits per video, in the order each video's best hit
// appears: at most perVideo moments per video, one hit per moment
// (searchResult.admits), hits whose video has no row dropped. maxVideos caps
// the videos and maxMoments the moments overall; zero means no cap.
//
// maxMoments budgets the moments actually emitted, so a video that hits
// perVideo yields the rest of the budget to the videos below it instead of
// swallowing it. The Search endpoint and the MCP search tool both group
// through here, with maxMatchesPerVideo; only an MCP search scoped to one
// video passes singleVideoMatches.
func groupHits(hits []rag.Hit, byID map[string]*videos.Video, maxVideos, maxMoments, perVideo int) []*searchResult {
	out := make([]*searchResult, 0)
	byVideo := make(map[string]*searchResult)
	emitted := 0
	for _, h := range hits {
		if maxMoments > 0 && emitted >= maxMoments {
			break
		}
		g, ok := byVideo[h.VideoID]
		if !ok {
			v := byID[h.VideoID]
			if v == nil || (maxVideos > 0 && len(out) >= maxVideos) {
				continue
			}
			g = &searchResult{Video: toVideoDTO(v)}
			byVideo[h.VideoID] = g
			out = append(out, g)
		}
		if len(g.Matches) >= perVideo || !g.admits(h) {
			continue
		}
		emitted++
		g.Matches = append(g.Matches, searchMatch{
			StartSeconds: h.StartSeconds,
			Snippet:      matchSnippet(h),
			Distance:     h.Distance,
			Kind:         h.Kind,
		})
	}
	return out
}

// retrieveFind runs the keyword lane alone, honouring FTS5 operators. It makes
// no network call at all, so it cannot degrade — and when the words are not in
// the library it correctly returns nothing.
func (s *server) retrieveFind(ctx context.Context, q string) []rag.Hit {
	match := rag.ParseFTSQuery(q)
	if match == "" {
		return nil
	}
	hits, err := s.rag.SearchFTS(ctx, match, searchCandidates)
	if err != nil {
		// A malformed expression should be impossible (ParseFTSQuery re-emits
		// from recognized tokens), so this is a real fault worth logging rather
		// than a routine miss.
		slog.Warn("find lane failed", "area", "search", "match", match, logging.Err(err))
		return nil
	}
	return hits
}

// retrieveAsk runs both lanes and fuses them, weighted so literal matches beat
// merely-nearest ones. The vector lane is distance-bounded: without that it
// returns k rows for any query whatsoever, which is why an unrelated question
// used to come back full of confident nonsense.
// retrieveAsk fuses the lanes askLanes built. A caller that needs to know WHICH
// lane a hit came from — the answer's coverage list does, so it can keep the
// recall floor out — uses askLanes directly.
// retrieveAsk keeps the raw question and nothing else. The query-understanding
// step belongs to /api/search/answer, which streams and can tell the reader that
// a pre-step is running; this endpoint answers a direct API caller with JSON and
// would only pay the latency without anywhere to report it. Such a call logs
// understand=skipped, so the two paths are told apart in the log rather than
// guessed at.
// This endpoint also applies no filter: the structured half of a question is
// extracted by the same understanding step it skips, so there is nothing here to
// resolve a channel name or a "unwatched" from. A JSON caller that wants a
// narrowed search has /api/videos' own filters for that.
func (s *server) retrieveAsk(ctx context.Context, q string) []rag.Hit {
	lanes, diag := s.askLanes(ctx, q, "", rag.Filter{}, nil)
	fused := rag.FuseWeighted(lanes, searchCandidates)
	diag.log(q, fused)
	return fused
}

// askLanes builds every lane one Ask retrieval fuses, and returns the diagnostic
// alongside them. The caller logs it: handleAnswer waits until it knows which
// excerpts the model was actually given, which is the only number that says
// whether a lane changed what was READ rather than merely what was found.
//
// topic is the question with its framing stripped (see understand.go), or "" for
// no second vector lane.
//
// filter is the structured half of the same question — the channel it named, the
// "unwatched" in it — already resolved to ids and validated (see
// resolve_channel.go). It narrows EVERY lane, keyword and vector alike, because a
// reader who asked about one channel does not want the recall floor answering
// from another. rag.Filter{} means the whole library, which is what every caller
// but handleAnswer passes.
//
// qv carries the embedded query across calls. A relaxation pass re-runs
// retrieval with the filter dropped, and it must not pay a second embedding
// round-trip to ask the same question of a wider set — the vectors do not depend
// on the filter. nil means "embed and discard", which is what a caller that runs
// once wants.
func (s *server) askLanes(ctx context.Context, q, topic string, filter rag.Filter, qv *queryVectors) ([]rag.Lane, askDiag) {
	lanes := make([]rag.Lane, 0, 6)

	// Keyword lane, relaxed in steps: a natural question ANDs its function words
	// and matches nothing, so fall through to content-terms-only, to prefixes, and
	// finally to OR.
	//
	// The ladder used to stop at the first rung returning ANY row, and "any" is far
	// too weak a test of whether a rung has answered. Measured: "what are
	// transients and what material do we have on them?" puts every function word in
	// the strict rung (0 rows), falls to "transients" AND "material" — and that
	// matches exactly ONE chunk in ONE video. The ladder declared victory there, so
	// the floor that finds 56 videos never ran, and Ask answered from a single
	// keyword chunk while the plain keyword search beside it showed six videos.
	//
	// So a rung counts as having answered when it offers enough DISTINCT VIDEOS to
	// be evidence, not when it offers a row. Every rung that runs is kept as its
	// own lane at its own weight, and FuseWeighted dedups on video and ordinal — so
	// a chunk two rungs both found outscores one only the floor found, and a
	// precise query's precise chunk stays on top with the floor's videos underneath
	// it rather than in place of it.
	//
	// Be precise about what this costs, because it is not free. Only a rung that
	// reaches keywordVideoTarget on its own stops the descent — so a question whose
	// precise rung matches, say, three genuinely relevant videos now runs the
	// prefix and floor rungs too, and the breadth pass in chooseExcerpts spends
	// five of its eight slots on floor videos that merely share one prefixed word.
	// The precise videos keep the top of the ranking and the depth pass, so the
	// evidence is still mostly theirs (7 of 12 excerpts in that shape), but they no
	// longer have the set to themselves the way they did before.
	//
	// Taken deliberately, in this direction: a question the library answers from
	// three videos is not well served by being told about three videos when the
	// reader can see six in the search box next to it. The failure being fixed —
	// answering from one chunk — was far worse than the dilution being accepted.
	// Widening the bar is what to revisit if focused answers turn out to suffer.
	diag := askDiag{topic: topic, rawLane: -1, topicLane: -1}

	// The vector half (embed, then both KNN lanes) runs BESIDE the keyword
	// ladder, never after it. It depends on nothing the ladder produces, so the
	// reader waits for the slower of the two rather than for both — and a slow
	// floor rung can no longer leave the vector lane no time at all: in
	// production the floor ran 23 s of a 25 s tool deadline and the KNN was
	// interrupted after 0 s, failing a search the vector lane could answer.
	start := time.Now()
	// reuse is the one place "this pass embeds or reuses the memo" is decided.
	reuse := qv != nil && qv.done
	var semantic chan semanticResult
	embedded := make(chan struct{}) // closed once the query vectors are there
	if s.embedder != nil {
		// Set whether the vectors are computed here or reused from the first pass
		// of a relaxed search: either way this question got embedded.
		diag.embedQueried = true
		var memo *queryVectors
		if reuse {
			m := *qv
			memo = &m
		}
		// Cancelled only when this returns, never by the wait's own bound: while
		// the ladder still runs, a KNN past it costs the reader nothing.
		semCtx, cancelSem := context.WithCancel(ctx)
		defer cancelSem()
		semantic = make(chan semanticResult, 1) // buffered: the send never blocks
		go func() { semantic <- s.semanticLanes(semCtx, q, topic, filter, memo, embedded) }()
	}

	ftsStart := time.Now()
	videosSeen := make(map[string]bool)
	for _, tier := range rag.BuildFTSQueries(q) {
		// Before the call, not after: a rung that errors still queried sqlite and
		// still cost the reader the wait.
		diag.ftsQueried = true
		// The floor gets its own budget, so a floor that matches most of the
		// library degrades to the rungs above it instead of eating the deadline
		// the vector lane and the caller need. The AND rungs keep ctx: they are
		// the precise matches, and cutting them on a cold disk would leave the
		// answer semantic-only.
		rungCtx, cancelRung := ctx, context.CancelFunc(func() {})
		if tier.Weight == rag.WeightKeywordAny {
			budget, ok := s.floorBudgetFor(ctx)
			if !ok {
				// Too little left to finish a floor (1.6 s cold on production):
				// a round-trip that is cut at once is all cost, no rows.
				slog.Warn("keyword floor skipped, no time left", "area", "search", "budget", budget)
				diag.ftsTimedOut = true
				diag.rungs = append(diag.rungs, fmt.Sprintf("w%.1f=skipped/0ms", tier.Weight))
				break
			}
			rungCtx, cancelRung = context.WithTimeout(ctx, budget)
		}
		rungStart := time.Now()
		hits, err := s.rag.SearchFTSFiltered(rungCtx, tier.Match, searchCandidates, filter)
		rungTook := time.Since(rungStart)
		rungMs := rungTook.Milliseconds()
		timedOut := err != nil && rungCtx.Err() != nil && ctx.Err() == nil
		cancelRung()
		if timedOut {
			// The floor's own budget, not the caller giving up: the rungs above
			// stand, and the search goes on with them and the vector lane.
			slog.Warn("keyword floor out of time", "area", "search", "rung", tier.Weight, "took", rungTook)
			diag.ftsTimedOut = true
			diag.rungs = append(diag.rungs, fmt.Sprintf("w%.1f=timeout/%dms", tier.Weight, rungMs))
			break
		}
		if err != nil {
			slog.Warn("FTS degraded", "area", "search", "rung", tier.Weight, "took", rungTook, logging.Err(err))
			// Recorded like any other rung that ran. ftsMs below counts the time
			// this rung burned before failing, so leaving it out of the ladder
			// prints a total the rungs cannot account for — a rung that errors
			// after twenty seconds is the single most worth seeing.
			diag.ftsFailed = true
			diag.rungs = append(diag.rungs, fmt.Sprintf("w%.1f=err/%dms", tier.Weight, rungMs))
			break
		}
		// EVERY RUNG THAT RAN IS RECORDED, including one that matched nothing.
		// This used to `continue` before the append, so a rung that queried sqlite
		// and came back empty left no trace — and an empty rung costs the same
		// scan as a full one. On a ladder where the total is measured in seconds,
		// the rungs that cost it and found nothing are the ones worth seeing.
		if len(hits) == 0 {
			diag.rungs = append(diag.rungs, fmt.Sprintf("w%.1f=0h/0v/%dms", tier.Weight, rungMs))
			continue
		}
		// The rung decides how much its lane counts: a query that only matched
		// once relaxed to "any one content word" is a recall floor, not evidence.
		// The weight rides on the rung itself, since the ladder skips rungs that
		// would repeat one another.
		lanes = append(lanes, rag.Lane{Hits: hits, Weight: tier.Weight})
		for _, h := range hits {
			videosSeen[h.VideoID] = true
		}
		// The ms is what the whole ladder's cost has to be attributed to. ftsMs
		// is one total across up to four rungs, and the floor rung — "any one
		// content word", the widest query the ladder can build — is a different
		// animal from the strict one. Without a per-rung figure a slow ladder
		// cannot be told from one slow rung.
		diag.rungs = append(diag.rungs,
			fmt.Sprintf("w%.1f=%dh/%dv/%dms", tier.Weight, len(hits), distinctVideos(hits), rungMs))
		if len(videosSeen) >= ladderVideoTarget(filter) {
			break
		}
	}

	ladderEnd := time.Now()
	diag.ftsMs = ladderEnd.Sub(ftsStart).Milliseconds()

	var semOver <-chan struct{} // nil never fires
	if until, ok := s.semanticWaitUntil(ctx, start, len(lanes) > 0); ok {
		waitCtx, cancelWait := context.WithDeadline(ctx, until)
		defer cancelWait()
		semOver = waitCtx.Done()
	}
	got, arrived := awaitSemantic(semantic, semOver)
	switch {
	case arrived:
		if !reuse && qv != nil {
			*qv = got.vectors
		}
		diag.embedMs, diag.vectorMs = got.waitSpans(ladderEnd)
		diag.embedTookMs, diag.vectorTookMs = got.tookSpans()
		diag.semRaw, diag.semTopic = got.semRaw, got.semTopic
		// Keyword lanes first, then raw, then topic: the order the lanes always
		// had, so fusion ties break the same way.
		if got.rawOK {
			diag.rawLane = len(lanes)
			lanes = append(lanes, got.raw)
		}
		if got.topicOK {
			diag.topicLane = len(lanes)
			lanes = append(lanes, got.topic)
		}
	case semantic != nil:
		// Walked away from. The whole wait is billed to the step it was stuck in.
		waited, took := time.Since(ladderEnd).Milliseconds(), time.Since(start).Milliseconds()
		select {
		case <-embedded:
			diag.vectorMs, diag.vectorTookMs = waited, took
		default:
			diag.embedLate = true
			diag.embedMs, diag.embedTookMs = waited, took
		}
		if ctx.Err() != nil {
			// The caller's end, not the budget's.
			diag.semRaw.failed = true
			break
		}
		diag.semRaw.timedOut = true
		slog.Warn("semantic search out of time", "area", "search", "took", millis(took), "embedded", !diag.embedLate)
	}

	diag.retrievalMs = time.Since(start).Milliseconds()
	return lanes, diag
}

// floorBudgetMax caps the OR floor rung. Past it the floor is cut and the
// answer is built from the rungs above it and the vector lanes. The floor-only
// passages that costs are the loosest the search has: weight 0.4, below the
// vector lane, and kept out of the coverage list (relevantVideos).
const floorBudgetMax = 10 * time.Second

// floorBudgetMin is the least a caller's deadline may leave the floor; below
// it the floor is skipped and the search reported partial, as if it had timed
// out.
const floorBudgetMin = 250 * time.Millisecond

// floorBudgetFor bounds the floor rung: floorBudgetMax, or half of what is left
// when the caller's deadline (the MCP tool's) is nearer, so the vector lane and
// the result assembly keep the rest. ok is false when that half is under
// floorBudgetMin.
func (s *server) floorBudgetFor(ctx context.Context) (budget time.Duration, ok bool) {
	budget = s.floorBudget
	if budget <= 0 {
		budget = floorBudgetMax
	}
	least := s.floorMinimum
	if least <= 0 {
		least = floorBudgetMin
	}
	if dl, has := ctx.Deadline(); has {
		half := time.Until(dl) / 2
		if half < least {
			return half, false
		}
		budget = min(budget, half)
	}
	return budget, true
}

// semanticWaitUntil is when a search with a deadline stops waiting for the
// vector half (embedding and KNN). With keyword hits in hand, after three fifths
// of the time it had: 15 s of the MCP tool's 25 s. The rest is for reading the
// found videos' rows, seconds of their own on a cold disk. Without any there is
// nothing to save, so it waits for nine tenths. ok is false without a deadline:
// Ask waits for the vector half.
//
// In production a first search after hours idle ran its KNN for 29.8 s (0.3 s
// for the next one), and the 82 videos the keyword rungs had found after 10 s
// were lost with it.
func (s *server) semanticWaitUntil(ctx context.Context, start time.Time, keywordHits bool) (until time.Time, ok bool) {
	dl, has := ctx.Deadline()
	if !has {
		return time.Time{}, false
	}
	wait := dl.Sub(start) * 9 / 10
	if keywordHits {
		wait = dl.Sub(start) * 3 / 5
	}
	if s.semanticBudget > 0 {
		wait = min(wait, s.semanticBudget)
	}
	return start.Add(wait), true
}

// awaitSemantic waits for the vector half until over fires, then walks away:
// sqlite-vec honours a cancel only between its reads, which on a cold disk came
// 6.6 s after the deadline. A result already there wins over a budget that is
// up, so a slow ladder cannot discard it. ok is false with no result.
func awaitSemantic(semantic <-chan semanticResult, over <-chan struct{}) (got semanticResult, ok bool) {
	if semantic == nil {
		return got, false
	}
	select {
	case got = <-semantic:
		return got, true
	default:
	}
	select {
	case got = <-semantic:
		return got, true
	case <-over:
		return got, false
	}
}

// semanticResult is the vector half of one retrieval, built beside the keyword
// ladder and handed back whole: the goroutine never writes the shared askDiag.
type semanticResult struct {
	// vectors are this pass's embedding, made here or the reused memo.
	vectors queryVectors

	raw, topic       rag.Lane
	rawOK, topicOK   bool
	semRaw, semTopic semLaneDiag

	// When the vector half started and when the embedding and the KNN
	// finished, so askLanes can bill only the part the reader waited for beyond
	// the ladder (waitSpans) and still log what each really cost (tookSpans).
	start, embedEnd, vectorEnd time.Time
}

// tookSpans is what the embedding and the KNN really cost, overlap or not. A
// slow KNN hidden behind a slower ladder bills 0 in waitSpans; this is where
// it still shows.
func (r semanticResult) tookSpans() (embedMs, vectorMs int64) {
	return r.embedEnd.Sub(r.start).Milliseconds(), r.vectorEnd.Sub(r.embedEnd).Milliseconds()
}

// waitSpans splits the time the reader waited on the vector half, after the
// ladder ended, into its embed and KNN parts. The vector half runs beside the
// ladder, and the answer panel draws stages as a sequence that sums to the
// wall clock, so a span counts only what it added past ladderEnd:
// fts + embed + vector ≈ retrieval.
func (r semanticResult) waitSpans(ladderEnd time.Time) (embedMs, vectorMs int64) {
	embedMs = max(0, r.embedEnd.Sub(ladderEnd).Milliseconds())
	vectorMs = max(0, r.vectorEnd.Sub(maxTime(ladderEnd, r.embedEnd)).Milliseconds())
	return embedMs, vectorMs
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// semanticLanes embeds the question (or reuses memo) and runs both vector
// lanes. BOTH vector queries go out in ONE embedding request: the topic lane
// costs a lane, not a round-trip.
func (s *server) semanticLanes(ctx context.Context, q, topic string, filter rag.Filter, memo *queryVectors, embedded chan<- struct{}) semanticResult {
	r := semanticResult{start: time.Now()}
	if memo != nil {
		// Second pass over the same question: reuse rather than re-embed.
		// Billed as 0ms, which is what it cost.
		r.vectors = *memo
	} else {
		inputs := []string{q}
		if topic != "" {
			inputs = append(inputs, topic)
		}
		vecs, err := s.embedder.Embed(ctx, inputs)
		r.vectors = queryVectors{done: true, vecs: vecs, err: err}
	}
	r.embedEnd = time.Now()
	r.vectorEnd = r.embedEnd
	if r.vectors.err != nil {
		// Semantic unavailable (endpoint down/misconfigured); fall back to
		// FTS-only rather than failing the whole search.
		slog.Warn("semantic degraded, using FTS only", "area", "search", logging.Err(r.vectors.err))
		return r
	}
	if len(r.vectors.vecs) == 0 {
		return r
	}
	close(embedded)
	// The two vector queries are independent reads, so they run side by side. A
	// reply too short to hold the second vector is a misbehaving endpoint, not a
	// reason to fail: the topic lane simply does not run and the log says it
	// returned nothing.
	var wg sync.WaitGroup
	wg.Go(func() {
		r.raw, r.rawOK = s.semanticLane(ctx, r.vectors.vecs[0], rag.WeightSemantic, filter, &r.semRaw)
	})
	if topic != "" && len(r.vectors.vecs) > 1 {
		wg.Go(func() {
			r.topic, r.topicOK = s.semanticLane(ctx, r.vectors.vecs[1], rag.WeightSemanticTopic, filter, &r.semTopic)
		})
	}
	wg.Wait()
	r.vectorEnd = time.Now()
	return r
}

// semanticLane runs one vector query and records what the two bounds did to it.
// Both lanes go through here so the raw and topic lanes cannot drift apart in
// how they are bounded — which matters more than usual, because comparing their
// distance ranges on the same question is the measurement that says whether
// DefaultMaxDistance and SemanticSpread still hold once a rewritten query is in
// play. They were calibrated against raw questions only.
func (s *server) semanticLane(ctx context.Context, vec []float32, weight float64, filter rag.Filter, d *semLaneDiag) (rag.Lane, bool) {
	// The filter is applied INSIDE the KNN, not to its output — see
	// RetrieveWithinFiltered. That is what keeps semanticCandidates meaningful
	// under a filter: 40 nearest chunks among the ones the reader asked about,
	// rather than 40 nearest overall of which a narrow channel owns none.
	hits, err := s.rag.RetrieveWithinFiltered(ctx, vec, semanticCandidates, s.searchMaxDistance, filter)
	if err != nil {
		slog.Warn("semantic retrieve degraded", "area", "search", logging.Err(err))
		d.failed = true
		return rag.Lane{}, false
	}
	d.ran = true
	if len(hits) == 0 {
		return rag.Lane{}, false
	}
	// The absolute bound says "not about anything"; the spread says "not about
	// THIS, given what this query actually found". Both are needed — on a query
	// the library covers well every row clears the absolute bound, and the spread
	// is the only thing that can tell the sixth genuinely relevant chunk from the
	// seventh merely-nearest one.
	//
	// A negative searchMaxDistance is the documented opt-out from bounding the
	// vector lane, so it opts out of BOTH: an operator who asks for unbounded KNN
	// gets unbounded KNN, not a floor they cannot see in any setting.
	d.bounded, d.boundedVideos = len(hits), distinctVideos(hits)
	d.nearest, d.farthest = hits[0].Distance, hits[len(hits)-1].Distance
	if s.searchMaxDistance > 0 {
		hits = rag.WithinSpread(hits, rag.SemanticSpread)
	}
	d.kept, d.keptVideos = len(hits), distinctVideos(hits)
	return rag.Lane{Hits: hits, Weight: weight}, true
}

// askDiag is what one Ask retrieval did, gathered so it can be logged as a
// single line.
//
// It exists because this hybrid is genuinely hard to reason about from the
// outside, and reasoning about it from the outside is exactly how it went wrong:
// three rounds of tuning were aimed at the keyword lane because fts_chunks can be
// read with the sqlite CLI, while vec_chunks needs the sqlite-vec module that is
// compiled into this binary and cannot. The keyword side got measured because it
// was measurable, not because it was the problem.
//
// So the vector lane's numbers are the point of this: how many rows the KNN
// returned inside the distance bound, how many the spread then kept, and the
// distances at both ends. Those say whether the embedding already finds the
// library's coverage and is merely outvoted at fusion — WeightSemantic is 0.6
// against a strict rung's 1.0 — or whether it is weak because the raw question,
// conversational framing and all, is what gets embedded.
// semLaneDiag is one vector lane's numbers. There are two lanes now — the raw
// question and its stripped topic — and they are recorded separately on purpose:
// the totals cannot say whether the rewrite contributed anything, and "did the
// rewrite help or hurt" is the only question this whole step has to answer.
type semLaneDiag struct {
	// ran distinguishes a lane that returned nothing from a lane that never
	// ran at all. Without it, "no topic lane" and "a topic lane the bound
	// emptied" read identically, and they mean opposite things.
	ran bool
	// failed is the vector store erroring, which is a THIRD state: without it a
	// broken RetrieveWithin prints the same "-" as a lane that never ran, and the
	// log would read as "no topic lane" on the one occasion it matters most.
	failed bool
	// timedOut is the wait for the vector half given up (semanticWaitUntil).
	// Only a caller with a deadline gives up, so never Ask.
	timedOut               bool
	bounded, boundedVideos int
	kept, keptVideos       int
	nearest, farthest      float64
}

func (d semLaneDiag) String() string {
	if d.timedOut {
		return "timeout"
	}
	if d.failed {
		return "err"
	}
	if !d.ran {
		return "-"
	}
	// A lane that ran and matched nothing has no distances to report. Printing
	// the zero values as "0.000..0.000" would put a measurement in the field
	// that was never taken — and this field is precisely the recalibration data
	// for DefaultMaxDistance, so a fabricated 0.000 is the worst thing it could
	// say.
	if d.bounded == 0 {
		return "0h/0v"
	}
	return fmt.Sprintf("%dh/%dv→%dh/%dv %.3f..%.3f",
		d.bounded, d.boundedVideos, d.kept, d.keptVideos, d.nearest, d.farthest)
}

// secondLadderMarker separates the two ladders in keyword_rungs when a filtered
// search found nothing and the search was re-run wide: the rungs of both passes
// are reported, because ftsMs on that path is the sum of both. It says a SECOND
// LADDER RAN, which is not the same as relaxed=true — the re-run happens either
// way, and only a re-run that found something relaxes the filter.
const secondLadderMarker = "|rerun|"

type askDiag struct {
	rungs []string
	// ftsFailed is a keyword rung erroring (the ladder stops there). Ask
	// shrugs it off; the MCP search tool must not report "no results" when
	// both lanes actually failed.
	ftsFailed bool
	// ftsTimedOut is the floor's own budget running out (floorBudgetFor), a
	// separate state from ftsFailed: the rungs above stand and the search is
	// partial, not failed. Without it a slow floor read as "both lanes failed".
	ftsTimedOut bool
	semRaw      semLaneDiag
	semTopic    semLaneDiag
	// embedLate is a wait given up before the embedding was back: no KNN ran,
	// so nothing is warmer for a second try.
	embedLate bool

	// The query-understanding step, filled by the caller that ran it.
	topic        string
	counting     bool
	understand   string
	understandMs int64

	// The structured half of the question, also filled by the caller.
	//
	// All four are needed to tell apart failures that look identical from
	// outside. filters is what was APPLIED; filtersDropped is what the model
	// produced and Go refused; unresolved is a channel the library does not
	// have; relaxed says the filter found nothing and was dropped. A search that
	// quietly returned the whole library could be any of the last three, and
	// they call for different fixes — a prompt change, a resolver change, or
	// nothing at all.
	filters        string
	filtersDropped []string
	unresolved     []string
	relaxed        bool

	// The spans are additive (fts + embed + vector ≈ retrieval), because the
	// answer panel draws them as a sequence summing to the wall clock. The
	// vector half runs beside the ladder, so embed and vector bill only the wait
	// it added past the ladder's end (semanticResult.waitSpans): 0 when it was
	// done first.
	embedMs, ftsMs, vectorMs, retrievalMs int64
	// What the embedding and the KNN really took, logged beside the additive
	// spans: a KNN overlapped by a slower ladder bills vectorMs 0 but is still
	// the number to read when vector search itself is slow.
	embedTookMs, vectorTookMs int64

	// Whether each retrieval step ACTUALLY HAPPENED, as opposed to how long it
	// took. The two are not the same question and a duration cannot answer it: a
	// step that never ran and a step that ran in under a millisecond both report
	// 0ms.
	//
	// The answer trace needs this and nothing else does. Its whole claim is that
	// it lists the steps that ran, so it may not infer "the library was searched"
	// from the absence of an error — BuildFTSQueries returns no tiers at all for
	// a query with no usable terms, a nil embedder skips the semantic block
	// wholesale, and an Embed that fails leaves both vector lanes unrun. Each of
	// those used to draw a row for work nobody did.
	//
	// ftsQueried means at least one MATCH went to sqlite, whether or not it
	// matched anything — a search that ran and found nothing did run.
	ftsQueried bool
	// embedQueried means the question was turned into a vector for this request,
	// including the relaxation pass that reuses the memoized one: the embedding
	// happened, it simply was not paid for twice.
	embedQueried bool

	// excerpts is the attribution the caller fills in once it knows which
	// passages the model was actually handed: the total, and how many of them
	// each lane family had found. It is the only field that separates "the
	// rewrite changed retrieval" from "the rewrite changed what was READ", and
	// those come apart often — the vector lanes are outranked by three keyword
	// rungs, so a lane can win rows and still lose every excerpt slot.
	//
	// attributed separates "no lane contributed an excerpt" from "excerpts were
	// never looked at here" — /api/search?mode=ask has no excerpts to attribute,
	// and four zeroes would read as the lanes having contributed nothing.
	attributed                      bool
	excerpts                        int
	fromRaw, fromTopic, fromKeyword int
	// fromFloor is the OR rung's own count, held apart from fromKeyword.
	//
	// The rungs were counted as one family because they overlap by construction,
	// and that is still right for the three above the floor. The floor is not one
	// of them: it matches ANY ONE content word, so "bike" alone qualifies a
	// passage, and a lane that means "shares a word with the question" is not
	// evidence the way "contains every word the reader typed" is.
	//
	// Merged into the family, an excerpt set assembled entirely from the floor
	// printed the same kw=9 as one the strict rung found — so the log could not
	// tell an answer built on evidence from an answer built on a net. That
	// distinction is what search_handlers.go's own ladder comment predicts will
	// matter ("the breadth pass spends five of its eight slots on floor videos"),
	// and it was the one number missing when a bad answer had to be diagnosed.
	fromFloor int
	// Chunk kinds among the passages actually read. A set that is mostly summary
	// chunks failed differently from one that is mostly transcript: a summary is
	// one vector averaging a whole video, so it matches broad questions loosely
	// and answers them vaguely. The totals cannot say which happened.
	excTranscript, excSummary, excChapter, excInDepth int
	// chosenIDs names the passages themselves, in the order the model read them,
	// for the Debug line beside the Info one.
	//
	// The counts above say what SHAPE the excerpt set had; only the ids say WHICH
	// passages, which is what has to be read back out of the database when an
	// answer makes a claim the videos do not support. Without them a bad answer
	// can only be investigated by re-running the query and hoping retrieval is
	// deterministic enough to hand back the same set.
	//
	// Debug rather than Info because this is twelve ids per Ask against one line,
	// and it is only wanted when an answer is already suspect.
	chosenIDs []string

	// Which lane index is which. The two vector lanes carry the SAME weight by
	// design, so weight cannot identify them and the attribution above would
	// otherwise have nothing to key on. -1 means the lane never ran.
	rawLane, topicLane int
}

// attribute counts how many of the passages the model was actually given came
// from each lane family.
//
// Passages are keyed by video AND CHUNK ORDINAL — the same key FuseWeighted
// dedups on, and the only one that is unique. Video plus start second is not: a
// chapter chunk carries the transcript of its own span, so one moment is indexed
// twice under two kinds, which is what minMomentGapSeconds exists to hide. Keyed
// on the pair, a lane holding the chapter rendering would be credited for the
// transcript rendering the answer actually read.
//
// The counts overlap on purpose. A passage found by the topic lane AND a keyword
// rung counts once for each, because the question being asked is "did this lane
// contribute to what was read", not "which single lane owns this row".
func (d *askDiag) attribute(lanes []rag.Lane, chosen []rag.Hit) {
	d.attributed = true
	d.excerpts = len(chosen)
	if len(chosen) == 0 {
		return
	}
	key := func(h rag.Hit) string {
		return h.VideoID + ":" + strconv.Itoa(h.Ordinal)
	}
	read := make(map[string]bool, len(chosen))
	d.chosenIDs = make([]string, 0, len(chosen))
	// The kind counters are the only fields here filled by ADDING rather than by
	// assigning, so they are the only ones that would carry a previous call's
	// numbers into this one. Every other field overwrites and is idempotent by
	// construction; these are reset so the whole function is.
	d.excTranscript, d.excSummary, d.excChapter, d.excInDepth = 0, 0, 0, 0
	for _, h := range chosen {
		read[key(h)] = true
		d.chosenIDs = append(d.chosenIDs, key(h))
		// Kinds are counted off chosen itself rather than off the lanes: a passage
		// is one kind however many lanes found it, so counting per lane would
		// multiply it by its own popularity.
		switch h.Kind {
		case rag.KindSummary:
			d.excSummary++
		case rag.KindChapter:
			d.excChapter++
		case rag.KindInDepth:
			d.excInDepth++
		default:
			// Rows written before the kind column, and anything unrecognized,
			// count as transcript — which is what Store.Upsert already defaults
			// a blank kind to.
			d.excTranscript++
		}
	}
	count := func(lane rag.Lane) int {
		seen := make(map[string]bool)
		for _, h := range lane.Hits {
			if k := key(h); read[k] {
				seen[k] = true
			}
		}
		return len(seen)
	}
	keywordSeen := make(map[string]bool)
	floorSeen := make(map[string]bool)
	for i, lane := range lanes {
		switch {
		case i == d.rawLane:
			d.fromRaw = count(lane)
		case i == d.topicLane:
			d.fromTopic = count(lane)
		case lane.Weight <= rag.WeightKeywordAny:
			// The floor keeps its own count. Same test relevantVideos uses to keep
			// floor-only videos out of the coverage list, spelled the same way so
			// the two cannot drift: what is too weak to claim a video covers the
			// subject is the thing worth knowing about the excerpts too.
			for _, h := range lane.Hits {
				if k := key(h); read[k] {
					floorSeen[k] = true
				}
			}
		default:
			// The remaining keyword rungs are several lanes over one ladder, and
			// they overlap heavily by construction — a chunk the strict rung found
			// is usually found by the prefix rung too. Counting them as one family
			// avoids a number larger than the excerpt count itself.
			for _, h := range lane.Hits {
				if k := key(h); read[k] {
					keywordSeen[k] = true
				}
			}
		}
	}
	d.fromKeyword = len(keywordSeen)
	d.fromFloor = len(floorSeen)
}

// log writes the line. Info rather than Debug: an Ask is user-initiated and rare,
// one line per retrieval is not noise, and a diagnostic nobody can see without
// redeploying at a different level is a diagnostic nobody uses.
func (d askDiag) log(q string, fused []rag.Hit) {
	rungs := "none"
	if len(d.rungs) > 0 {
		rungs = strings.Join(d.rungs, " ")
	}
	understand := d.understand
	if understand == "" {
		understand = string(understandSkipped)
	}
	// "-" for a path that never had excerpts to attribute, matching semLaneDiag.
	excerpts := "-"
	if d.attributed {
		excerpts = fmt.Sprintf("%d raw=%d topic=%d kw=%d floor=%d t%d/s%d/c%d/d%d",
			d.excerpts, d.fromRaw, d.fromTopic, d.fromKeyword, d.fromFloor,
			d.excTranscript, d.excSummary, d.excChapter, d.excInDepth)
	}
	slog.Info("ask retrieval",
		"q", q,
		// The extracted query, beside the raw one. If a rewrite ever mangles a
		// question this is the field that shows it, and it is why the pair is
		// logged rather than just the topic.
		"topic", d.topic,
		"counting", d.counting,
		"understand", understand,
		"understand_took", millis(d.understandMs),
		// What the question asked for structurally and what became of it. A
		// filter that silently vanished is the failure mode this whole feature
		// introduces, and these four fields are the only place it is visible.
		"filters", orDash(d.filters),
		"filters_dropped", orDash(strings.Join(d.filtersDropped, "|")),
		"channels_unresolved", orDash(strings.Join(d.unresolved, "|")),
		"relaxed", d.relaxed,
		"keyword_rungs", rungs,
		// bounded → kept, plus the distance range, per lane. Comparing the two
		// ranges on one question is the recalibration data for DefaultMaxDistance
		// and SemanticSpread, both tuned before a rewritten query existed.
		"semantic_raw", d.semRaw.String(),
		"semantic_topic", d.semTopic.String(),
		"fused", fmt.Sprintf("%dh/%dv", len(fused), distinctVideos(fused)),
		"excerpts", excerpts,
		// The additive spans, then what embedding and KNN really took.
		"embed", millis(d.embedMs), "fts", millis(d.ftsMs),
		"vector", millis(d.vectorMs), "retrieval", millis(d.retrievalMs),
		"embed_took", millis(d.embedTookMs), "vector_took", millis(d.vectorTookMs),
	)
	// Which passages, in reading order, for the case where the shape above is not
	// enough and the excerpts themselves have to be pulled from the database.
	if len(d.chosenIDs) > 0 {
		slog.Debug("ask excerpts", "q", q, "chunks", strings.Join(d.chosenIDs, " "))
	}
}

// millis turns a span the answer trace counts in whole milliseconds back into
// a duration, which is what a log attr takes.
func millis(ms int64) time.Duration { return time.Duration(ms) * time.Millisecond }

// orDash keeps an absent value out of the log as "-" rather than as an empty
// string, so a field that was never set reads differently from one deliberately
// set to nothing — the same convention semLaneDiag.String uses.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// distinctVideos counts how many different videos a set of hits covers, which is
// the number that matters for every bound in this file: hits are cheap, videos
// are what the reader sees.
func distinctVideos(hits []rag.Hit) int {
	seen := make(map[string]struct{}, len(hits))
	for _, h := range hits {
		seen[h.VideoID] = struct{}{}
	}
	return len(seen)
}

// matchSnippet prefers the keyword lane's match-centred window and falls back
// to the head of the chunk for a hit that only the vector lane found (where
// there is no single matched term to centre on).
func matchSnippet(h rag.Hit) string {
	if h.Snippet != "" {
		return h.Snippet
	}
	return snippet(h.Text)
}

// snippet truncates s to a short preview, appending an ellipsis when
// truncated. 160 runes is generous enough for a search-result line without
// risking an oversized response body. It slices on a rune boundary — cutting
// mid-rune would emit replacement characters mid-word for any non-ASCII text.
func snippet(s string) string {
	rs := []rune(s)
	if len(rs) <= 160 {
		return s
	}
	return string(rs[:160]) + "…"
}

// handleReprocess answers POST /api/videos/{id}/reprocess: re-runs the whole
// post-import pipeline for one video. It resets the summary_status to pending
// and re-queues the analysis (summarize → classify → embed), and clears the
// SponsorBlock refresh sentinel so segments re-fetch too. Returns 202 once the
// summary job is enqueued. This is the Player's manual recovery action when a
// step went wrong (e.g. a summarize that failed).
func (s *server) handleReprocess(w http.ResponseWriter, r *http.Request) {
	if s.videos == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "videos are not configured")
		return
	}
	id := r.PathValue("id")
	v, err := s.videos.Get(id)
	if err != nil {
		httpx.ServerError(w, r, err, "get video failed")
		return
	}
	if v == nil {
		httpx.WriteError(w, http.StatusNotFound, "video not found")
		return
	}
	// The pipeline reads the .vtt and nothing else, so the transcript is the only
	// precondition: a subtitle-less video has nothing to (re)summarize, and
	// re-enqueuing would flip a valid summary to no_transcript. Point the caller
	// at re-download (Phase 3.1b) instead of corrupting the summary.
	//
	// media_path is deliberately NOT part of the gate, and neither is
	// status='tombstoned'. A tombstone takes the media file only; the transcript
	// stays on the row, so a swept video is still rebuildable and rejecting it
	// here would make it permanently unsearchable the moment its chunks needed
	// rebuilding. Since migration 0027 this asks whether the text exists rather
	// than whether a path column happens to be set — a pointer standing in for
	// the thing itself is exactly what used to make this gate lie.
	if !v.HasTranscript {
		httpx.WriteError(w, http.StatusConflict, "no transcript present; re-download to restore before reprocessing")
		return
	}
	// An in-flight download is the one status that does disqualify: the .vtt
	// subtitle_path names is about to be rewritten under the summarizer (a
	// re-download of a tombstoned video keeps the old path while yt-dlp fetches
	// a new file), and the download's own success path enqueues a summary job of
	// its own — so reprocessing now risks a summary built from a half-written
	// transcript, which the second job then skips over because summary <> ''.
	// Wait for the file to land; the download re-runs the pipeline anyway.
	if v.Status == videos.StatusQueued || v.Status == videos.StatusDownloading {
		httpx.WriteError(w, http.StatusConflict, "download in progress; the transcript is being replaced")
		return
	}
	if s.summaryJobs == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "summaries are not configured")
		return
	}
	// The reset and the job are one transaction (videos.Store.ResetAndEnqueueSummary
	// says what is wiped and why); a refused request leaves the video exactly
	// as it was, and a queued job never runs on top of a half-wiped row.
	if _, err := s.videos.ResetAndEnqueueSummary(id); err != nil {
		if errors.Is(err, videos.ErrNotFound) {
			// Swept or deleted between the lookup above and the write.
			httpx.WriteError(w, http.StatusNotFound, "video not found")
			return
		}
		httpx.ServerError(w, r, err, "reprocess failed")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
