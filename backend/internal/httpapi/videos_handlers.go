package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/trick77/peeq/internal/media"
	"github.com/trick77/peeq/internal/store"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"
)

// videoDTO is the JSON shape returned by the videos API. It mirrors
// videos.Video, translating the zero-value sentinel used internally
// (empty string / nil) into fields the frontend can read directly — the
// "Expires in N days" UI is watched_at + settings.retention_days.
type videoDTO struct {
	ID              string `json:"id"`
	URL             string `json:"url"`
	Title           string `json:"title"`
	ChannelID       string `json:"channel_id"`
	ChannelName     string `json:"channel_name"`
	DurationSeconds int64  `json:"duration_seconds,omitempty"`
	PublishedAt     string `json:"published_at,omitempty"`
	Description     string `json:"description,omitempty"`
	HasThumbnail    bool   `json:"has_thumbnail"`
	// ThumbnailVersion goes in the poster's URL, which is what lets that
	// response be cached as immutable: the URL changes exactly when the bytes
	// do. Omitted when there is no poster, where has_thumbnail already said so.
	ThumbnailVersion string `json:"thumbnail_version,omitempty"`
	HasMedia         bool   `json:"has_media"`
	FilesizeBytes    int64  `json:"filesize_bytes,omitempty"`
	FormatUsed       string `json:"format_used,omitempty"`
	// The media facts the player's stat strip shows, as ffprobe reported them
	// ("mp4", "h264", 1080, "aac"). omitempty on purpose: an unprobed video
	// omits the columns rather than rendering blanks. Friendly wording
	// ("H.264", "1080p") is the UI's job, not the wire's, so it can change
	// without a migration.
	MediaContainer        string  `json:"media_container,omitempty"`
	VideoCodec            string  `json:"video_codec,omitempty"`
	VideoHeight           int64   `json:"video_height,omitempty"`
	AudioCodec            string  `json:"audio_codec,omitempty"`
	Availability          string  `json:"availability"`
	Status                string  `json:"status"`
	ErrorMessage          string  `json:"error_message,omitempty"`
	Watched               bool    `json:"watched"`
	WatchedAt             string  `json:"watched_at,omitempty"`
	ResumePositionSeconds float64 `json:"resume_position_seconds"`
	// StateVersion is the row's watched-state generation counter. The Player
	// echoes it back on every resume POST so a watched toggle made elsewhere
	// can't be undone by a client that never saw it — see videos.SetResume
	// and issue #97.
	StateVersion int64 `json:"state_version"`
	Favorite     bool  `json:"favorite"`
	// ChannelKeepReads is the channel's keep_reads: what a Delete keeps (the
	// confirm dialog says which).
	ChannelKeepReads     bool                     `json:"channel_keep_reads"`
	DownloadedAt         string                   `json:"downloaded_at,omitempty"`
	SponsorblockSegments []sponsorblockSegmentDTO `json:"sponsorblock_segments,omitempty"`
	Summary              string                   `json:"summary"`
	// InDepth is the in-depth summary, set by handleGetVideo only; "" when the
	// video has none.
	InDepth       string          `json:"in_depth,omitempty"`
	Chapters      json.RawMessage `json:"chapters,omitempty"`
	KeyPoints     json.RawMessage `json:"key_points,omitempty"`
	SummaryStatus string          `json:"summary_status"`
	// Indexed is whether search can currently find this video, derived from
	// videos.Video.Indexed(). It is separate from SummaryStatus on purpose: an
	// embedding failure leaves a finished, readable summary behind, so reporting
	// it as summary_status='error' made the Player claim the summary had failed
	// while displaying it. The two states are independent and now say so.
	Indexed  bool   `json:"indexed"`
	Category string `json:"category"`
	// Subcategories are set by handleGetVideo only (their own table, 0046),
	// primary first; omitted for a video the classifier has not labelled.
	Subcategories []subcategoryDTO `json:"subcategories,omitempty"`
	AudioLanguage string           `json:"audio_language"`
	HasSubtitles  bool             `json:"has_subtitles"`
	// CaptionError is why the caption fetcher's last attempt failed, for a video
	// it gave up on (no_transcript, no transcript). Empty when that attempt ran
	// cleanly and found no track — and on the list endpoints, which never set it.
	CaptionError string `json:"caption_error,omitempty"`
	// MediaType/LiveStatus/YTTags/YTCategories are YouTube's own facts about
	// the video, straight from yt-dlp. Note Category (peeq's classification
	// enum) and YTCategories (YouTube's labels) are different things that
	// happen to share a word.
	MediaType    string          `json:"media_type,omitempty"`
	LiveStatus   string          `json:"live_status,omitempty"`
	YTTags       json.RawMessage `json:"yt_tags,omitempty"`
	YTCategories json.RawMessage `json:"yt_categories,omitempty"`
	// What the chat model has spent analysing this video, summed over every
	// attempt. Chat only — embedding tokens come from a different endpoint and
	// are not folded in. ChatCachedTokens is a SUBSET of ChatPromptTokens, not
	// an addition to it.
	//
	// All omitempty together: a video analysed before this shipped has zeros
	// across the board, and the panel drops the whole group rather than
	// claiming nothing was spent.
	ChatPromptTokens     int64 `json:"chat_prompt_tokens,omitempty"`
	ChatCachedTokens     int64 `json:"chat_cached_tokens,omitempty"`
	ChatCompletionTokens int64 `json:"chat_completion_tokens,omitempty"`
}

// sponsorblockSegmentDTO is one entry of the parsed sponsorblock_segments
// column (sponsorblock.Segment is what both writers marshal, in this exact
// shape). The player auto-skips [StartTime, EndTime) ranges client-side.
type sponsorblockSegmentDTO struct {
	Category  string  `json:"category"`
	StartTime float64 `json:"start_time"`
	EndTime   float64 `json:"end_time"`
}

// parseSponsorblockSegments decodes the stored JSON text column. A blank or
// malformed value (including "[]", the empty-but-valid case) yields a nil
// slice, which the omitempty tag above then drops from the response
// entirely rather than emitting "sponsorblock_segments": [].
func parseSponsorblockSegments(raw string) []sponsorblockSegmentDTO {
	if raw == "" {
		return nil
	}
	var segs []sponsorblockSegmentDTO
	if err := json.Unmarshal([]byte(raw), &segs); err != nil || len(segs) == 0 {
		return nil
	}
	return segs
}

// rawJSONOrNil turns a stored JSON-text column (chapters/key_points) into a
// json.RawMessage so the client receives an actual array, not a
// double-encoded string. A blank or malformed value yields a JSON RawMessage
// of an empty array ("[]") rather than nil — belt-and-suspenders so the
// frontend's `chapters: Chapter[]` / `key_points: string[]` types can always
// safely .map() the field, even if a row ever stored "" or something
// unparsable, without relying solely on the migration's '[]' column default.
func rawJSONOrNil(raw string) json.RawMessage {
	if raw == "" || !json.Valid([]byte(raw)) {
		return json.RawMessage("[]")
	}
	return json.RawMessage(raw)
}

// toVideoDTO maps a store row to its JSON shape. media_path itself is
// never exposed (it's a server-local filesystem path); callers get a
// has_media bool and use GET .../stream to play it.
func toVideoDTO(v *videos.Video) videoDTO {
	return videoDTO{
		ID:                    v.ID,
		URL:                   v.URL,
		Title:                 v.Title,
		ChannelID:             v.ChannelID,
		ChannelName:           v.ChannelName,
		DurationSeconds:       v.DurationSeconds,
		PublishedAt:           v.PublishedAt,
		Description:           v.Description,
		HasThumbnail:          v.HasThumbnail,
		ThumbnailVersion:      v.ThumbnailVersion,
		HasMedia:              v.MediaPath != "",
		FilesizeBytes:         v.FilesizeBytes,
		FormatUsed:            v.FormatUsed,
		MediaContainer:        v.MediaContainer,
		VideoCodec:            v.VideoCodec,
		VideoHeight:           v.VideoHeight,
		AudioCodec:            v.AudioCodec,
		Availability:          v.Availability,
		Status:                v.Status,
		ErrorMessage:          v.ErrorMessage,
		Watched:               v.Watched,
		WatchedAt:             v.WatchedAt,
		ResumePositionSeconds: v.ResumePositionSeconds,
		StateVersion:          v.StateVersion,
		Favorite:              v.Favorite,
		ChannelKeepReads:      v.ChannelKeepReads,
		DownloadedAt:          v.DownloadedAt,
		SponsorblockSegments:  parseSponsorblockSegments(v.SponsorblockSegments),
		Summary:               v.Summary,
		Chapters:              rawJSONOrNil(v.Chapters),
		KeyPoints:             rawJSONOrNil(v.KeyPoints),
		SummaryStatus:         v.SummaryStatus,
		Indexed:               v.Indexed(),
		Category:              v.Category,
		AudioLanguage:         v.AudioLanguage,
		HasSubtitles:          v.HasTranscript,
		MediaType:             v.MediaType,
		LiveStatus:            v.LiveStatus,
		YTTags:                rawJSONOrNil(v.YTTags),
		YTCategories:          rawJSONOrNil(v.YTCategories),
		ChatPromptTokens:      v.ChatUsage.PromptTokens,
		ChatCachedTokens:      v.ChatUsage.CachedTokens,
		ChatCompletionTokens:  v.ChatUsage.CompletionTokens,
	}
}

// handleListVideos returns the video library, optionally narrowed by
// ?filter=all|unwatched|watched|favorites (see videos.Store.List for exact
// filter semantics; an unrecognized/empty filter means "all") and
// independently by ?category=<id>, which is ANDed with ?filter= rather than
// replacing it. An empty or unrecognized category value means "all
// categories" (see videos.Store.List). ?q= narrows by a case-insensitive
// title substring search, and
// ?sort=newest|oldest|added_newest|added_oldest|longest|title controls
// ordering (unrecognized/empty falls back to newest). newest/oldest are the
// default and mean the video's release date; the added_* pair means when peeq
// fetched the file, with never-downloaded videos last.
func (s *server) handleListVideos(w http.ResponseWriter, r *http.Request) {
	if s.videos == nil {
		httpx.WriteJSON(w, http.StatusOK, []videoDTO{})
		return
	}
	channelID := r.URL.Query().Get("channel")
	channelName := ""
	if channelID != "" && s.channels != nil {
		if c, cerr := s.channels.Get(channelID); cerr == nil && c != nil {
			channelName = c.Name
		} else if n, found, nerr := s.channels.NameFromVideos(channelID); nerr == nil && found {
			channelName = n
		}
	}
	all, err := s.videos.List(videos.ListOptions{
		Filter:      r.URL.Query().Get("filter"),
		Category:    r.URL.Query().Get("category"),
		Query:       r.URL.Query().Get("q"),
		Sort:        r.URL.Query().Get("sort"),
		ChannelID:   channelID,
		ChannelName: channelName,
	})
	if err != nil {
		httpx.ServerError(w, r, err, "list videos failed")
		return
	}
	out := make([]videoCardDTO, 0, len(all))
	for i := range all {
		out = append(out, toVideoCardDTO(&all[i]))
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// videoCardDTO is one row of the video list: what a grid card draws, and no
// more. The whole video (description, summary, chapters, media facts) is
// GET /api/videos/{id}, which the Player asks for when a card is opened.
type videoCardDTO struct {
	ID                    string  `json:"id"`
	Title                 string  `json:"title"`
	ChannelID             string  `json:"channel_id"`
	ChannelName           string  `json:"channel_name"`
	DurationSeconds       int64   `json:"duration_seconds,omitempty"`
	PublishedAt           string  `json:"published_at,omitempty"`
	HasThumbnail          bool    `json:"has_thumbnail"`
	ThumbnailVersion      string  `json:"thumbnail_version,omitempty"`
	HasMedia              bool    `json:"has_media"`
	Status                string  `json:"status"`
	Watched               bool    `json:"watched"`
	WatchedAt             string  `json:"watched_at,omitempty"`
	ResumePositionSeconds float64 `json:"resume_position_seconds"`
	Favorite              bool    `json:"favorite"`
	DownloadedAt          string  `json:"downloaded_at,omitempty"`
	Category              string  `json:"category"`
}

// toVideoCardDTO maps a row read with videos.Store.List.
func toVideoCardDTO(v *videos.Video) videoCardDTO {
	return videoCardDTO{
		ID:                    v.ID,
		Title:                 v.Title,
		ChannelID:             v.ChannelID,
		ChannelName:           v.ChannelName,
		DurationSeconds:       v.DurationSeconds,
		PublishedAt:           v.PublishedAt,
		HasThumbnail:          v.HasThumbnail,
		ThumbnailVersion:      v.ThumbnailVersion,
		HasMedia:              v.MediaPath != "",
		Status:                v.Status,
		Watched:               v.Watched,
		WatchedAt:             v.WatchedAt,
		ResumePositionSeconds: v.ResumePositionSeconds,
		Favorite:              v.Favorite,
		DownloadedAt:          v.DownloadedAt,
		Category:              v.Category,
	}
}

// handleVideoCounts answers the Library's chip row: how many videos each
// status chip and each category under it would show, scoped to ?q= like the
// list itself. It is what lets the Library populate its chips without
// fetching every row of the library.
func (s *server) handleVideoCounts(w http.ResponseWriter, r *http.Request) {
	if s.videos == nil {
		httpx.WriteJSON(w, http.StatusOK, emptyCounts())
		return
	}
	counts, err := s.videos.Counts(videos.CountOptions{
		Query: r.URL.Query().Get("q"),
	})
	if err != nil {
		httpx.ServerError(w, r, err, "count videos failed")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, counts)
}

// emptyCounts is the zero chip row: every filter present at 0 with no
// categories, so the client never sees a missing key.
func emptyCounts() videos.Counts {
	c := videos.Counts{
		Filters:    map[string]int{},
		Categories: map[string]map[string]int{},
	}
	for _, f := range videos.CountFilters {
		c.Filters[f] = 0
		c.Categories[f] = map[string]int{}
	}
	return c
}

// handleGetVideo returns one video by id, 404 if it doesn't exist.
func (s *server) handleGetVideo(w http.ResponseWriter, r *http.Request) {
	v, ok := s.lookupVideo(w, r)
	if !ok {
		return
	}
	dto := toVideoDTO(v)
	// Here and not in toVideoDTO: the text lives in its own table (0039), and
	// the library list builds that DTO once per card for a field no card shows.
	// A failed read costs the page one collapsed card, not the page: logged,
	// and the field stays empty.
	if v.SummaryStatus == videos.SummaryDone {
		text, err := s.videos.InDepth(v.ID)
		if err != nil {
			slog.WarnContext(r.Context(), "read in-depth summary failed", "video_id", v.ID, logging.Err(err))
		}
		dto.InDepth = text
	}
	// Same terms as the in-depth text: a failed read costs the details row.
	subs, err := s.videos.SubcategoriesCtx(r.Context(), v.ID)
	if err != nil {
		slog.WarnContext(r.Context(), "read subcategories failed", "video_id", v.ID, logging.Err(err))
	}
	dto.Subcategories = toSubcategoryDTOs(subs)
	// Only the one state the reason explains, so every other video's page costs
	// no extra query.
	if s.ledger != nil && v.SummaryStatus == videos.SummaryNoTranscript && !v.HasTranscript {
		msg, err := s.ledger.CaptionLastError(v.ID)
		if err != nil {
			httpx.ServerError(w, r, err, "get video failed")
			return
		}
		dto.CaptionError = msg
	}
	httpx.WriteJSON(w, http.StatusOK, dto)
}

// embeddingsDTO is what the player's Search index card reads: what the vector
// index holds for one video.
//
// Its own endpoint rather than fields on videoDTO, because the counts need a
// GROUP BY over transcript_chunks and that DTO is also built once per row by
// the library list — a subquery there would be paid on every card in the grid
// to feed a card only the player shows.
type embeddingsDTO struct {
	// Model/Dimensions come off the video row, so they describe the embeddings
	// that are actually stored, not whatever the server is configured with
	// today. Omitted for a video that was never indexed, where the columns are
	// blank and printing "0 dimensions" would be a claim rather than a gap.
	Model      string `json:"model,omitempty"`
	Dimensions int    `json:"dimensions,omitempty"`
	Chunks     int    `json:"chunks"`
	Tokens     int    `json:"tokens"`
	// Kinds is sorted by count, largest first: transcript windows always
	// dominate, so the row that carries the video is the row that reads first.
	Kinds []embeddingKindDTO `json:"kinds"`
}

// embeddingKindDTO is one chunk kind's share of the index — "transcript",
// "chapter", "summary", or whatever rag.BuildVideoChunks emits next. The wire
// carries the pipeline's own word; the friendly label is the UI's job.
type embeddingKindDTO struct {
	Kind   string `json:"kind"`
	Count  int    `json:"count"`
	Tokens int    `json:"tokens"`
}

// handleVideoEmbeddings reports the video's presence in the search index.
//
// A video with nothing indexed is a 200 with zero chunks, not a 404: the video
// exists and the honest answer about it is "nothing yet". Only a missing video,
// or a server with no rag store at all, is an error.
func (s *server) handleVideoEmbeddings(w http.ResponseWriter, r *http.Request) {
	v, ok := s.lookupVideo(w, r)
	if !ok {
		return
	}
	if s.rag == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "search is not configured")
		return
	}
	kinds, err := s.rag.ChunkStats(r.Context(), v.ID)
	if err != nil {
		httpx.ServerError(w, r, err, "video embeddings failed")
		return
	}
	out := embeddingsDTO{
		Model:      v.EmbedModel,
		Dimensions: v.EmbedDim,
		Kinds:      make([]embeddingKindDTO, 0, len(kinds)),
	}
	for _, k := range kinds {
		out.Chunks += k.Count
		out.Tokens += k.Tokens
		out.Kinds = append(out.Kinds, embeddingKindDTO{Kind: k.Kind, Count: k.Count, Tokens: k.Tokens})
	}
	// Ties broken by kind name so the card's rows do not reshuffle between two
	// requests that describe the same index.
	sort.Slice(out.Kinds, func(i, j int) bool {
		if out.Kinds[i].Count != out.Kinds[j].Count {
			return out.Kinds[i].Count > out.Kinds[j].Count
		}
		return out.Kinds[i].Kind < out.Kinds[j].Kind
	})
	httpx.WriteJSON(w, http.StatusOK, out)
}

// handleDeleteVideo is the manual DELETE endpoint. It always removes the media
// file; what else goes is the channel's keep_reads: on, the video is tombstoned
// (row, poster, transcript and search index kept, for watched history and a
// re-download); off, it is purged and only the ledger row remembers it.
// Never-delete-a-playing-video is a sweeper concern, not this endpoint's.
func (s *server) handleDeleteVideo(w http.ResponseWriter, r *http.Request) {
	v, ok := s.lookupVideo(w, r)
	if !ok {
		return
	}

	// The row is the source of truth, so it is written first: a tombstone that
	// fails leaves the file where the still-'downloaded' row says it is. The
	// other order left a downloaded row pointing at a file that was gone. A
	// file that then cannot be removed is an orphan for the operator, not a
	// failure for the user — the library state is already right.
	//
	// Remove tombstones or purges by the channel's keep_reads; the sweeper
	// goes through the same call.
	purged, err := s.videos.Remove(*v)
	if err != nil {
		httpx.ServerError(w, r, err, "delete video failed")
		return
	}
	if err := media.RemoveTombstonedVideoFiles(s.mediaDir, v.MediaPath); err != nil {
		// The path goes in the log because the row no longer holds it.
		slog.Warn("tombstoned media removal failed", "video_id", v.ID, "media_path", v.MediaPath, logging.Err(err))
	}
	// A deleted video must not stay "now playing" — the rail would keep offering
	// to reopen it. Belt and braces with playback.Store.Get's own status filter,
	// which the tombstone (row kept, status flipped) is why we need at all.
	s.clearPlaybackIfPointing(r, v.ID)
	status := "tombstoned"
	if purged {
		status = "purged"
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": status})
}

// favoriteRequest is the optional body of POST .../favorite. When absent or
// unparsable, the endpoint toggles the current value instead.
type favoriteRequest struct {
	Favorite *bool `json:"favorite"`
}

// handleFavoriteVideo sets (or toggles, if no body/field given) the
// favorite flag.
func (s *server) handleFavoriteVideo(w http.ResponseWriter, r *http.Request) {
	v, ok := s.lookupVideo(w, r)
	if !ok {
		return
	}
	var req favoriteRequest
	if !decodeJSONLenient(w, r, &req, maxJSONBody) { // empty/invalid body => toggle
		return
	}

	newVal := !v.Favorite
	if req.Favorite != nil {
		newVal = *req.Favorite
	}
	if err := s.videos.SetFavorite(v.ID, newVal); err != nil {
		httpx.ServerError(w, r, err, "set favorite failed")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"favorite": newVal})
}

// categoryRequest is the required body of POST .../category.
type categoryRequest struct {
	Category *string `json:"category"`
}

// handleCategoryVideo sets a video's category by hand, from the Player. The
// write is unconditional on purpose: the user overrules the model, never the
// other way round. What makes the choice stick without a "set by a human"
// flag is the other side — the classifier writes through
// videos.Store.SetCategoryIfUnset, which refuses a row that already has one.
//
// The id must be an exact enum member: unlike a model reply, which
// videos.NormalizeCategory repairs, a bad id here is a caller bug and is
// worth a 400 rather than a silent downgrade to 'uncategorized'.
func (s *server) handleCategoryVideo(w http.ResponseWriter, r *http.Request) {
	v, ok := s.lookupVideo(w, r)
	if !ok {
		return
	}
	var req categoryRequest
	if !httpx.DecodeJSONWith(w, r, &req, maxJSONBody, httpx.DecodeOptions{BadRequest: "category (string) is required"}) {
		return
	}
	if req.Category == nil {
		httpx.WriteError(w, http.StatusBadRequest, "category (string) is required")
		return
	}
	if !videos.ValidCategory(*req.Category) {
		httpx.WriteError(w, http.StatusBadRequest, "unknown category")
		return
	}
	if err := s.videos.SetCategory(v.ID, *req.Category); err != nil {
		httpx.ServerError(w, r, err, "set category failed")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"category": *req.Category})
}

// watchedRequest is the required body of POST .../watched.
type watchedRequest struct {
	Watched *bool `json:"watched"`
}

// watchedResponse is the body of POST .../watched.
type watchedResponse struct {
	Watched      bool  `json:"watched"`
	StateVersion int64 `json:"state_version"`
}

// handleWatchedVideo is the manual watched toggle. true marks watched
// (without resetting watched_at if already set); false clears both watched
// and watched_at, rescuing the video from the retention sweep. Either
// direction resets resume_position_seconds to 0 — see videos.SetWatched.
// The response carries the new watched flag and the bumped state_version, but
// not the zeroed position: a client holding a local copy of the video has to
// zero that itself.
//
// Returning the version is not a convenience. The Player's watched toggle
// pauses and rewinds (#87), the spec fires a timeupdate on that seek even while
// paused, and the resulting resume POST would still carry the pre-toggle
// version — so without handing the new one back here, the very client that
// pressed the button would 409 against its own toggle and tell itself the video
// had been marked watched elsewhere.
func (s *server) handleWatchedVideo(w http.ResponseWriter, r *http.Request) {
	v, ok := s.lookupVideo(w, r)
	if !ok {
		return
	}
	var req watchedRequest
	if !httpx.DecodeJSONWith(w, r, &req, maxJSONBody, httpx.DecodeOptions{BadRequest: "watched (bool) is required"}) {
		return
	}
	if req.Watched == nil {
		httpx.WriteError(w, http.StatusBadRequest, "watched (bool) is required")
		return
	}
	version, err := s.videos.SetWatched(v.ID, *req.Watched)
	if err != nil {
		httpx.ServerError(w, r, err, "set watched failed")
		return
	}
	if *req.Watched {
		// Marking watched already zeroes the resume position, so leaving the
		// "now playing" pointer here would have the rail reopen a finished video
		// at 0:00. Un-watching means "I want this back", so it keeps the pointer.
		s.clearPlaybackIfPointing(r, v.ID)
	}
	httpx.WriteJSON(w, http.StatusOK, watchedResponse{Watched: *req.Watched, StateVersion: version})
}

// resumeRequest is the required body of POST .../resume.
type resumeRequest struct {
	Position *float64 `json:"position"`
	// StateVersion is the videos.state_version the client last read, echoed
	// back so a position written by a client that never saw a watched toggle
	// elsewhere can be refused (issue #97). Optional on purpose: nil skips the
	// check entirely, which keeps every non-Player caller — and an older cached
	// SPA bundle still pinging after a deploy — working exactly as before.
	StateVersion *int64 `json:"state_version"`
}

// resumeResponse is the body of POST .../resume. It reports the row's version
// after the write so the client can keep echoing a current value: SetResume's
// own >=90% auto-watch bumps it, and a client refreshing only from GET
// /api/videos/{id} would 409 against its own threshold crossing.
type resumeResponse struct {
	Position     float64 `json:"position"`
	StateVersion int64   `json:"state_version"`
	Watched      bool    `json:"watched"`
}

// handleResumeVideo records the player's resume position. The >=90%
// auto-watched rule (and its no-reset-on-rewatch guarantee) lives in
// videos.Store.SetResume; this handler is just the transport, plus the mapping
// of a stale echoed version to 409 so the losing client refetches instead of
// clobbering.
func (s *server) handleResumeVideo(w http.ResponseWriter, r *http.Request) {
	v, ok := s.lookupVideo(w, r)
	if !ok {
		return
	}
	var req resumeRequest
	if !httpx.DecodeJSONWith(w, r, &req, maxJSONBody, httpx.DecodeOptions{BadRequest: "position (number) is required"}) {
		return
	}
	if req.Position == nil {
		httpx.WriteError(w, http.StatusBadRequest, "position (number) is required")
		return
	}
	if *req.Position < 0 {
		httpx.WriteError(w, http.StatusBadRequest, "position must not be negative")
		return
	}
	version, watched, err := s.videos.SetResume(v.ID, *req.Position, req.StateVersion)
	if errors.Is(err, videos.ErrStaleVersion) {
		httpx.WriteError(w, http.StatusConflict, "video state changed on another device")
		return
	}
	if err != nil {
		httpx.ServerError(w, r, err, "set resume failed")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resumeResponse{Position: *req.Position, StateVersion: version, Watched: watched})
}

// handleStreamVideo serves the video's media file via http.ServeContent,
// which handles conditional requests and byte-range requests (the player
// needs Range support for seeking).
func (s *server) handleStreamVideo(w http.ResponseWriter, r *http.Request) {
	// A player re-issues range requests throughout playback, so this reads
	// the three columns it needs rather than the whole row.
	if s.videos == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "videos are not configured")
		return
	}
	v, err := s.videos.MediaRef(r.PathValue("id"))
	if err != nil {
		httpx.ServerError(w, r, err, "load video failed")
		return
	}
	if v == nil {
		httpx.WriteError(w, http.StatusNotFound, "video not found")
		return
	}
	if v.MediaPath == "" {
		httpx.WriteError(w, http.StatusNotFound, "no media for this video")
		return
	}
	// Record this access before serving so the retention sweeper's
	// now-playing guard (Task 12) sees an in-progress stream and skips this
	// video, even though the sweeper runs in a wholly separate package. A
	// player re-issues range requests throughout playback, so this keeps
	// firing for as long as the video is actually being watched.
	if s.streamAccess != nil {
		s.streamAccess.RecordAccess(v.ID)
	}
	safe, err := media.SafeMediaPath(s.mediaDir, v.MediaPath)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "media not available")
		return
	}
	f, err := os.Open(safe) //nolint:gosec // path comes from media.SafeMediaPath, which rejects traversal and symlink escape and returns the resolved path (see safepath_test.go)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "media not available")
		return
	}
	defer func() { _ = f.Close() }()

	stat, err := f.Stat()
	if err != nil {
		httpx.ServerError(w, r, err, "media not available")
		return
	}
	// ?download=1 turns the same stream into a save-to-disk. It has to be the
	// server that names the file: media_path is deliberately never exposed in
	// videoDTO, so the UI cannot know whether this video is .mp4, .webm or
	// .mkv, and an <a download="…"> guessing an extension would rename the
	// file to something that no longer matches its contents.
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", attachmentDisposition(
			downloadFilename(v.Title, v.ID, filepath.Ext(safe)),
		))
	}
	http.ServeContent(w, r, filepath.Base(safe), stat.ModTime(), f)
}

// downloadFilename builds the name a downloaded media file is saved under:
// the video's title, stripped of anything that upsets a filesystem, plus the
// real extension of the stored file. Falls back to the video id for titles
// that reduce to nothing (e.g. a purely CJK or emoji title).
func downloadFilename(title, id, ext string) string {
	base := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == ' ', r == '-', r == '_', r == '.':
			return r
		default:
			return '_'
		}
	}, title)
	base = strings.Trim(strings.TrimSpace(base), "._")
	if len(base) > 120 {
		base = strings.TrimSpace(base[:120])
	}
	if base == "" {
		base = id
	}
	return base + ext
}

// attachmentDisposition emits both the plain and the RFC 5987 encoded form of
// the filename, which is what browsers expect when the name may contain
// non-ASCII: the bare `filename` is the legacy fallback, `filename*` is the
// one every current browser actually reads.
func attachmentDisposition(name string) string {
	return fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s",
		name, url.PathEscape(name))
}

// handleVideoThumbnail serves the video's poster from the database (migration
// 0026). There is no filesystem lookup left here: the bytes are either stored on
// the row or the video has no poster, which is the whole point of the move — a
// path column could go stale under a perfectly good image, stored bytes cannot.
//
// 404 covers both "no video" and "video has no poster". Videos deleted to
// reclaim space keep theirs: a tombstone takes the media file, not the card.
func (s *server) handleVideoThumbnail(w http.ResponseWriter, r *http.Request) {
	// No video lookup first: the thumbnail read answers "no such video" and
	// "no thumbnail" alike with a 404, and this route is hit once per card
	// in the grid.
	if s.videos == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "videos are not configured")
		return
	}
	serveThumbnail(w, r, s.videos, r.PathValue("id"), imageOwnedHour)
}

// serveStoredImage writes one image held in the database — a video poster, a
// channel avatar or banner, an inbox poster. Every asset route funnels through
// here so they cannot drift on caching or content type.
//
// ServeContent gets the stored updated_at as the modification time, so
// conditional requests still work and a browser that already has the image gets
// a 304 instead of the bytes; the name carries the extension matching the stored
// mime, which is what makes the Content-Type right. The lookup stays with the
// caller — the stores are different types and only the writing is shared.
//
// The ETag is what makes that 304 dependable. Last-Modified alone rests on a
// stamp that is second-resolution, and missing entirely on the inbox's
// lazy-fetch path; a content hash is right on every path. ServeContent reads the
// header we set here, so it must go on before the call.
func serveStoredImage(w http.ResponseWriter, r *http.Request, mime string, data []byte, updatedAt string) {
	modTime, err := store.ParseTime(updatedAt)
	if err != nil {
		// An unparsable stamp only costs conditional requests, never the image:
		// a zero time makes ServeContent skip the Last-Modified header.
		modTime = time.Time{}
	}
	// A hash of the bytes, not the row's updated_at: the inbox's lazy-fetch
	// path builds its Thumbnail without a stamp, SQLite's datetime('now') has
	// second resolution, and the bytes are already in memory here.
	w.Header().Set("ETag", httpx.ETag(data))
	http.ServeContent(w, r, "image"+media.ThumbnailExtForMime(mime), modTime, bytes.NewReader(data))
}

// serveThumbnail writes one stored video poster, shared by the library and
// share-page endpoints so the two cannot drift. The caller passes its own
// Cache-Control because that is the one thing the two do not share: the library
// route is behind a session and the share route is behind a link.
func serveThumbnail(w http.ResponseWriter, r *http.Request, vs *videos.Store, videoID string, policy imagePolicy) {
	if vs == nil {
		httpx.WriteError(w, http.StatusNotFound, "thumbnail not available")
		return
	}
	t, err := vs.GetThumbnail(videoID)
	if err != nil {
		httpx.ServerError(w, r, err, "thumbnail not available")
		return
	}
	if t == nil {
		httpx.WriteError(w, http.StatusNotFound, "no thumbnail for this video")
		return
	}
	policy.apply(w, r)
	serveStoredImage(w, r, t.Mime, t.Bytes, t.UpdatedAt)
}

// handleRedownloadVideo re-queues a failed or tombstoned video for download.
// A fresh job row (attempts=0) is the "reset"; the worker's success path
// re-populates media and auto-enqueues a summary job, so re-download also
// re-indexes. Only error/tombstoned videos are eligible — re-downloading a
// queued/downloading video would double-enqueue, and a downloaded one is a
// no-op.
func (s *server) handleRedownloadVideo(w http.ResponseWriter, r *http.Request) {
	v, ok := s.lookupVideo(w, r)
	if !ok {
		return
	}
	if v.Status != videos.StatusError && v.Status != videos.StatusTombstoned {
		httpx.WriteError(w, http.StatusConflict, "only failed or removed videos can be re-downloaded")
		return
	}
	if s.jobs == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "downloads are not configured")
		return
	}
	// A video swept for age is watched with an aged watched_at, so simply
	// re-queueing it would leave it matching SweepCandidates and the next hourly
	// pass would reclaim the media this download is about to fetch. Restarting the
	// retention clock rescues it for a full retention_days instead.
	//
	// This used to mark the video unwatched, which bought the same rescue by
	// rewriting history: a tombstoned video is NOT always watched (the manual
	// Delete tombstones an unwatched video just as happily), and one that was
	// watched stayed watched in the only sense that matters — you watched it. The
	// lifecycle state and the watch state move independently.
	if err := s.videos.RestartRetentionClock(v.ID); err != nil {
		httpx.ServerError(w, r, err, "restart retention clock failed")
		return
	}
	// Status flip and job row in one transaction (videos.Store.EnqueueDownload).
	// The clock restart above stays outside it: it is idempotent and harmless
	// on its own if the enqueue then fails.
	if _, err := s.videos.EnqueueDownload(v.ID, downloadPriority); err != nil {
		httpx.ServerError(w, r, err, "enqueue failed")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// lookupVideo resolves {id} from the route and fetches the video, writing
// the appropriate error response (503 if the store isn't wired, 404 if the
// id is unknown) and returning ok=false if the caller should stop.
func (s *server) lookupVideo(w http.ResponseWriter, r *http.Request) (*videos.Video, bool) {
	if s.videos == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "videos are not configured")
		return nil, false
	}
	id := r.PathValue("id")
	v, err := s.videos.Get(id)
	if err != nil {
		httpx.ServerError(w, r, err, "get video failed")
		return nil, false
	}
	if v == nil {
		httpx.WriteError(w, http.StatusNotFound, "video not found")
		return nil, false
	}
	return v, true
}
