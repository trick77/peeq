// Package httpapi builds peeq's HTTP handler: the JSON API plus the embedded
// SPA. Phase 1 wires health, auth (dev auto-login + OIDC), the downloads
// queue, and the videos API (list/get/delete/stream/favorite/watched/
// resume); further archiving pipeline endpoints land in later phases.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/trick77/peeq/internal/channelmeta"
	"github.com/trick77/peeq/internal/channels"
	"github.com/trick77/peeq/internal/channelvideos"
	"github.com/trick77/peeq/internal/jobs"
	"github.com/trick77/peeq/internal/mcpserver"
	"github.com/trick77/peeq/internal/media"
	"github.com/trick77/peeq/internal/rag"
	"github.com/trick77/peeq/internal/settings"
	"github.com/trick77/peeq/internal/tokenauth"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/ship/kit/auth"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/sse"
)

// Deps are the dependencies needed to build the server.
type Deps struct {
	// Version is the running build version, reported to MCP clients.
	Version string
	// Ready are /readyz's checks (httpx.Health); the database ping in main.
	Ready []httpx.Check
	// Static serves the embedded SPA; may be nil in tests.
	Static http.Handler
	// Shell is the SPA's index.html. /s/{token} is served from it with Open
	// Graph meta injected, so a shared link unfurls into a card (share_meta.go).
	// Optional: when empty, that route delegates to Static like any other path.
	Shell []byte

	// OIDC drives the provider login; nil in dev mode, where login issues
	// DevAuthClaims instead, and then the callback answers 503.
	OIDC *auth.OIDC
	// Sessions signs and checks the session cookie that gates every
	// authenticated route. nil fails closed: every such route answers 401.
	Sessions *auth.Sessions
	// TokenMiddleware gates the machine endpoints on the API token. Optional:
	// when nil, PUT /api/machine/cookie returns 401 rather than being open.
	TokenMiddleware *tokenauth.TokenMiddleware
	// Settings is the singleton settings store backing the Settings API.
	Settings *settings.Store
	// Playback is the singleton "now playing" pointer store. Optional: when nil,
	// GET /api/playback reports an empty pointer and PUT is a no-op 200, so the
	// rail simply falls back to its in-memory behaviour rather than surfacing an
	// error for a convenience feature (see playback_handlers.go). Satisfied by
	// *playback.Store; see PlaybackStore for why a typed nil is not "nil" here.
	Playback PlaybackStore
	// DevAuthClaims, when Subject is non-empty, makes /api/auth/login create a
	// session directly from these claims instead of redirecting to OIDC. Only
	// ever set when BACKEND_AUTH_MODE=dev (see config's loopback-only guard).
	DevAuthClaims auth.Claims

	// Jobs is the download queue store backing the downloads API.
	Jobs *jobs.Store
	// Videos is the video metadata store backing the downloads API.
	Videos *videos.Store
	// ShareLinks backs the share-video feature: the owner endpoints under
	// /api/videos/{id}/share and the public, unauthenticated /api/s/{token}
	// routes. Optional: when nil, the owner endpoints return 503 and the
	// public routes 404 (revealing nothing).
	ShareLinks ShareLinkStore
	// PlaybackGrants backs direct playback: the owner endpoint under
	// /api/videos/{id}/playback-grant and the public, unauthenticated
	// /api/p/{token}/stream route AirPlay receivers fetch. Optional: when nil,
	// the owner endpoint returns 503 and the public route 404 (revealing
	// nothing). Gated additionally by the direct_stream_enabled setting.
	PlaybackGrants PlaybackGrantStore
	// PublicURL is the externally reachable base URL (config.PublicURL). Share
	// links are built against it; when empty the API returns a relative
	// /s/<token> path for the browser to resolve against its own origin.
	PublicURL string
	// MediaDir is the root directory downloaded media lives under. The
	// videos API resolves every stored media_path against it (rejecting
	// traversal/escape) before streaming or unlinking a file.
	MediaDir string
	// Runner fetches metadata for a video before it is enqueued. May be a
	// fake in tests; the real *ytdlp.Runner satisfies DownloadsRunner.
	Runner DownloadsRunner
	// Worker cancels running/pending jobs. Optional: when nil, cancel falls
	// back to marking a pending job canceled directly in the Jobs store.
	Worker DownloadsWorker
	// SSEHub fans out download progress/queue events to /api/downloads/stream
	// subscribers. Optional: when nil, the stream endpoint returns 503.
	SSEHub *sse.Hub[Event]
	// SSEHeartbeat is how long that stream stays silent before a keepalive.
	// Test-only: zero means the production default (sseHeartbeatInterval).
	SSEHeartbeat time.Duration
	// StreamAccess is notified on every /api/videos/{id}/stream request, so
	// the retention sweeper's now-playing guard (Task 12) can tell a
	// currently-playing video apart from a merely-eligible one. Optional:
	// when nil, the hook is skipped (no now-playing protection).
	StreamAccess StreamAccessRecorder
	// YTDLP backs the Settings page's yt-dlp version display and Update
	// button. Optional: when nil, both endpoints return 503 rather than
	// panic — a deployment without a resolvable yt-dlp binary still boots.
	YTDLP YTDLPVersioner

	// Channels is the tracked-channels/subscriptions store backing the
	// channels API. Optional: when nil, the channels endpoints return 503.
	Channels *channels.Store
	// ChannelResolver resolves a channel url to its authoritative UCID via
	// yt-dlp. Optional: when nil, POST /api/channels returns 503.
	ChannelResolver ChannelResolver
	// Metadata is the shared channel-metadata refresher: the fetch-and-store
	// step behind both the first-visit resolve here and the background weekly
	// refresh. Optional — when nil but Channels and ChannelResolver are set,
	// New builds an equivalent one, so a caller that does not run the
	// background worker (every test, today) needs no extra wiring. Production
	// passes the same instance the worker uses.
	Metadata *channelmeta.Refresher
	// Images fetches channel art from YouTube's CDN. Production passes
	// ytdlp.Runner.FetchImage, so each image is a turn in the YouTube queue.
	// Optional: when nil, channels are added without art.
	Images media.ImageFetcher
	// Background is the process lifetime: cancelled at shutdown. Background
	// work the handlers start (a channel's art fetch) runs on it, so a
	// shutdown stops it waiting for a turn. Optional: nil means never.
	Background context.Context
	// OnChannelArt fires when a background art fetch for a channel settles.
	// Test-only, like OnChannelResolved. nil in production.
	OnChannelArt func(channelID string)
	// OnKeptPurged fires when a keep_reads switch-off purge for a channel
	// settles. Test-only, like OnChannelArt. nil in production.
	OnKeptPurged func(channelID string)
	// StartWorker, when set, is handed the long-running work New owns — the
	// boot pass finishing any keep_reads switch-off purge a shutdown cut
	// short — so the process starts it with its other workers and waits for
	// it on shutdown. main.go passes its startWorker; nil (tests) starts
	// nothing.
	StartWorker func(name string, run func(context.Context))
	// QueueThumbnail asks for an inbox poster to be fetched in the background
	// (scan.Scheduler.QueueThumbnail) and reports whether it is on its way.
	// Optional: when nil, a missing poster just stays the placeholder.
	QueueThumbnail func(videoID, url string) bool

	// Ledger is the per-channel scan ledger (channel_videos) backing the
	// pending API. Optional: when nil, the pending endpoints return 503.
	Ledger *channelvideos.Store

	// Rag is the transcript-chunk/embedding store backing semantic search.
	// Optional: when nil, /api/search returns 503.
	//
	// It used to claim the delete-purge path too. That runs in the summarize
	// worker, and DeleteVideoChunks is deliberately absent from RagStore, so
	// the type now makes the old claim impossible rather than merely untrue.
	Rag RagStore
	// Embedder turns search query text into an embedding vector to match
	// against Rag. Optional: when nil, /api/search returns 503.
	Embedder SearchEmbedder
	// SearchMaxDistance bounds the semantic lane so an unrelated query comes
	// back empty instead of full of the least-distant noise.
	//
	// Zero means UNSET and resolves to rag.DefaultMaxDistance; a negative value
	// disables the bound. That way round on purpose: the zero value is what an
	// assembly that forgets this field gets, and it must not be the one that
	// silently restores "a KNN query can never fail".
	SearchMaxDistance float64
	// Ask streams the grounded answer for /api/search/answer. Optional: a nil
	// one degrades that endpoint to citations only, never to an error.
	Ask StreamCompleter
	// Understand runs the pre-retrieval query-understanding call: it separates a
	// question's topic from its framing so "what material about bike geometry do
	// we have" searches for bike geometry rather than for "material". Optional: a
	// nil one skips the step and searches the raw question, which is what Ask did
	// before it existed. See understand.go.
	Understand Completer
	// SummaryJobs enqueues a summary job for a video. Optional: when nil,
	// /api/videos/{id}/reprocess returns 503.
	SummaryJobs SummaryEnqueuer
	// Captions fetches the captions of a library video that has none, in the
	// background, behind POST /api/videos/{id}/fetch-captions. Optional: when
	// nil, that endpoint returns 503. *captionrefetch.Service satisfies it.
	Captions CaptionRefetcher
	// SummaryList reads the in-flight summary queue backing GET /api/summaries
	// (the Queue page's "being summarized" lane). Optional: when nil, that
	// endpoint reports an empty queue. Production wires the same
	// *summaryjobs.Store as SummaryJobs.
	SummaryList SummaryLister
	// Activity reads the background-work log backing GET /api/activity. Optional:
	// when nil, that endpoint returns 503. The /api/activity/upcoming projection
	// is built from Channels/Jobs/SummaryList and needs no separate dependency.
	Activity ActivityReader
	// ActivityWrite records the yt-dlp install the Update button performs.
	// Optional: when nil the update still runs, unrecorded.
	ActivityWrite ActivityWriter

	// AllowAnonymous mirrors the dev-only "reach YouTube without a cookie" flag
	// that the scan loop and the yt-dlp runner already honour. The scan endpoint
	// needs it so it does not report a check as blocked on a missing cookie
	// while the loop behind it is in fact scanning happily.
	AllowAnonymous bool

	// OnResumeYoutube is invoked after POST /api/youtube/resume clears the
	// kill-switch, so the shared failure monitor gets reset and the user gets
	// a fresh auto-pause window. Optional: when nil, resume only clears the
	// settings flag.
	OnResumeYoutube func()

	// OnChannelResolved fires after a background channel-metadata resolve
	// settles, successfully or not. Test-only: it exists so a test can wait
	// for the goroutine instead of sleeping. nil in production.
	OnChannelResolved func(channelID string)

	// ResolveCap bounds a channel metadata resolve once yt-dlp has started.
	// Test-only: zero means the production default (defaultResolveCap); a test
	// that needs a short cap sets it on its own server instead of a global.
	ResolveCap time.Duration

	// MCPToken is the bearer secret for POST /mcp (config.MCPToken). Empty
	// leaves the route unmounted, so it answers 404 like any unknown path.
	MCPToken string
}

// SearchEmbedder embeds free-text search queries into vectors comparable
// against Rag's stored chunk embeddings.
//
// Model is here rather than left to a type assertion because the answer trace
// NAMES the model that ran each step, and a name the panel silently drops when
// an assertion misses is worse than no panel: every other row would still be
// there, so the gap reads as "this step used nothing" rather than "we could not
// tell". Widening the interface makes the compiler ask every implementation.
type SearchEmbedder interface {
	Embed(ctx context.Context, inputs []string) ([][]float32, error)
	Model() string
}

// SummaryEnqueuer schedules a (re)summarize job for a video, returning the
// enqueued job's id.
type SummaryEnqueuer interface {
	Enqueue(videoID string) (int64, error)
}

// CaptionRefetcher starts a background caption fetch for a video and reports
// false, starting nothing, when one for that video is already in flight. It
// never waits on YouTube: the handler answers before the fetch has its turn.
type CaptionRefetcher interface {
	Start(videoID, rawURL string) bool
}

// YTDLPVersioner is the subset of *ytdlp.Runner the settings API needs to
// show/refresh the installed yt-dlp version. Unlike Metadata/Download, these
// calls never touch YouTube, so implementations should skip the cookie gate
// and throttle entirely.
//
// Latest reports the newest published yt-dlp release, when that answer was
// last confirmed, and why the last check failed (checkErr is empty when it
// succeeded). It reads a cache the version-check ticker fills rather than
// calling GitHub, so it is cheap enough to serve on every page load, and
// returns zero values before the first check completes. Its types are
// deliberately plain, so httpapi takes no import on the ytdlp package.
type YTDLPVersioner interface {
	Version(ctx context.Context) (string, error)
	UpdateLatest(ctx context.Context) (string, error)
	Latest(ctx context.Context) (latest string, checkedAt time.Time, checkErr string)
}

// StreamAccessRecorder is the narrow interface handleStreamVideo needs to
// feed the retention sweeper's now-playing guard. httpapi deliberately
// defines this itself (rather than importing the retention package) so the
// dependency points the other way: retention may depend on httpapi-shaped
// concepts, httpapi never depends on retention.
type StreamAccessRecorder interface {
	RecordAccess(id string)
}

type server struct {
	// understandPromptCache holds the Ask understand prompt built from the
	// channel subcategories in use (understand_prompt.go).
	understandPromptCache understandPromptCache

	version       string
	static        http.Handler
	shell         []byte
	oidc          *auth.OIDC
	sessions      *auth.Sessions
	tokenMW       *tokenauth.TokenMiddleware
	settings      *settings.Store
	playback      PlaybackStore
	devAuthClaims auth.Claims

	jobs   *jobs.Store
	videos *videos.Store
	// mcpAddMu serializes add_videos' check-then-enqueue: two overlapping
	// calls (a client retrying) would otherwise both see no active job and
	// both queue one. download_jobs has no unique active-job index.
	mcpAddMu       sync.Mutex
	shareLinks     ShareLinkStore
	playbackGrants PlaybackGrantStore
	publicURL      string
	mediaDir       string
	runner         DownloadsRunner
	worker         DownloadsWorker
	sseHub         *sse.Hub[Event]
	sseHeartbeat   time.Duration

	streamAccess StreamAccessRecorder
	ytdlp        YTDLPVersioner

	images     media.ImageFetcher
	background context.Context
	onArt      func(channelID string)
	// purgeMu guards purgeInFlight (channels whose switch-off purge is
	// running, so a second toggle does not start a second one over the same
	// rows) and purgeRerun (a switch-off that arrived meanwhile).
	purgeMu       sync.Mutex
	purgeInFlight map[string]bool
	purgeRerun    map[string]bool
	onKeptPurged  func(channelID string)
	// onPurgePass fires at the start of every purge pass. Test-only.
	onPurgePass func(channelID string)
	// artMu guards artInFlight: channels whose art is being fetched, so a
	// repeated Refresh does not queue the same two turns again.
	artMu       sync.Mutex
	artInFlight map[string]bool
	// resolveInFlight: channels with a page-visit resolve queued or running
	// (maybeResolveChannel), under artMu.
	resolveInFlight map[string]bool
	queueThumb      func(videoID, url string) bool

	channels        *channels.Store
	channelResolver ChannelResolver
	metadata        *channelmeta.Refresher

	ledger *channelvideos.Store

	rag               RagStore
	embedder          SearchEmbedder
	searchMaxDistance float64
	// floorBudget caps the keyword floor rung; zero is floorBudgetMax. A
	// field so tests can shorten it.
	floorBudget time.Duration
	// floorMinimum is the least a deadline may leave that rung; zero is
	// floorBudgetMin. A field so tests can raise it.
	floorMinimum time.Duration
	// semanticBudget caps the wait for the vector half below its share of the
	// caller's deadline (semanticWaitUntil); zero is no cap. A field so tests
	// can shorten it.
	semanticBudget time.Duration
	ask            StreamCompleter
	understand     Completer
	summaryJobs    SummaryEnqueuer
	captions       CaptionRefetcher
	summaryList    SummaryLister
	activity       ActivityReader
	activityWrite  ActivityWriter

	allowAnonymous bool

	onResumeYoutube func()

	onChannelResolved func(channelID string)

	resolveCap time.Duration
}

// New returns the fully wired HTTP handler.
func New(d Deps) http.Handler {
	// Resolve the bound once, here, so nothing downstream has to remember which
	// way the sentinel runs.
	maxDist := d.SearchMaxDistance
	switch {
	case maxDist == 0:
		maxDist = rag.DefaultMaxDistance
	case maxDist < 0:
		maxDist = 0 // explicit opt-out; rag treats non-positive as unbounded
	}
	s := &server{
		version:        d.Version,
		static:         d.Static,
		shell:          d.Shell,
		oidc:           d.OIDC,
		sessions:       d.Sessions,
		tokenMW:        d.TokenMiddleware,
		settings:       d.Settings,
		playback:       d.Playback,
		devAuthClaims:  d.DevAuthClaims,
		jobs:           d.Jobs,
		videos:         d.Videos,
		shareLinks:     d.ShareLinks,
		playbackGrants: d.PlaybackGrants,
		publicURL:      d.PublicURL,
		mediaDir:       d.MediaDir,
		runner:         d.Runner,
		worker:         d.Worker,
		sseHub:         d.SSEHub,
		sseHeartbeat:   d.SSEHeartbeat,
		streamAccess:   d.StreamAccess,
		ytdlp:          d.YTDLP,

		images:          d.Images,
		background:      d.Background,
		onArt:           d.OnChannelArt,
		purgeInFlight:   map[string]bool{},
		purgeRerun:      map[string]bool{},
		onKeptPurged:    d.OnKeptPurged,
		artInFlight:     map[string]bool{},
		resolveInFlight: map[string]bool{},
		queueThumb:      d.QueueThumbnail,

		channels:        d.Channels,
		channelResolver: d.ChannelResolver,
		metadata:        d.Metadata,

		ledger: d.Ledger,

		rag:               d.Rag,
		embedder:          d.Embedder,
		searchMaxDistance: maxDist,
		ask:               d.Ask,
		understand:        d.Understand,
		summaryJobs:       d.SummaryJobs,
		captions:          d.Captions,
		summaryList:       d.SummaryList,
		activity:          d.Activity,
		activityWrite:     d.ActivityWrite,

		allowAnonymous: d.AllowAnonymous,

		onResumeYoutube: d.OnResumeYoutube,

		onChannelResolved: d.OnChannelResolved,

		resolveCap: d.ResolveCap,
	}
	if s.resolveCap <= 0 {
		s.resolveCap = defaultResolveCap
	}
	if s.metadata == nil && s.channels != nil && s.channelResolver != nil {
		s.metadata = &channelmeta.Refresher{
			Channels: s.channels,
			Resolver: s.channelResolver,
			Images:   s.images,
			MediaDir: s.mediaDir,
		}
	}

	if d.StartWorker != nil && s.channels != nil && s.videos != nil {
		d.StartWorker("keep reads purge", s.resumeKeptPurges)
	}

	mux := http.NewServeMux()
	httpx.Health(mux, nil, d.Ready...)
	mux.HandleFunc("GET /api/auth/login", s.handleAuthLogin)
	tokenRoutes, streamRoutes := limiter(tokenRouteLimit), limiter(streamRouteLimit)
	mux.Handle("GET /api/auth/callback", limiter(callbackLimit)(http.HandlerFunc(s.handleAuthCallback)))
	mux.HandleFunc("GET /api/auth/logout", s.handleAuthLogout)
	mux.Handle("GET /api/auth/me", s.requireAuth(http.HandlerFunc(s.handleAuthMe)))
	mux.Handle("GET /api/videos", s.requireAuth(http.HandlerFunc(s.handleListVideos)))
	mux.Handle("GET /api/videos/counts", s.requireAuth(http.HandlerFunc(s.handleVideoCounts)))
	mux.Handle("GET /api/videos/{id}", s.requireAuth(http.HandlerFunc(s.handleGetVideo)))
	mux.Handle("DELETE /api/videos/{id}", s.requireAuth(http.HandlerFunc(s.handleDeleteVideo)))
	mux.Handle("POST /api/videos/{id}/favorite", s.requireAuth(http.HandlerFunc(s.handleFavoriteVideo)))
	mux.Handle("POST /api/videos/{id}/watched", s.requireAuth(http.HandlerFunc(s.handleWatchedVideo)))
	mux.Handle("POST /api/videos/{id}/category", s.requireAuth(http.HandlerFunc(s.handleCategoryVideo)))
	mux.Handle("POST /api/videos/{id}/resume", s.requireAuth(http.HandlerFunc(s.handleResumeVideo)))
	mux.Handle("POST /api/videos/{id}/redownload", s.requireAuth(http.HandlerFunc(s.handleRedownloadVideo)))
	mux.Handle("GET /api/videos/{id}/stream", s.requireAuth(http.HandlerFunc(s.handleStreamVideo)))
	mux.Handle("GET /api/videos/{id}/thumbnail", s.requireAuth(http.HandlerFunc(s.handleVideoThumbnail)))
	mux.Handle("GET /api/videos/{id}/subtitles", s.requireAuth(http.HandlerFunc(s.handleVideoSubtitles)))
	mux.Handle("GET /api/videos/{id}/embeddings", s.requireAuth(http.HandlerFunc(s.handleVideoEmbeddings)))
	// Owner-facing share controls (create/status/stop) — session-gated.
	mux.Handle("POST /api/videos/{id}/share", s.requireAuth(http.HandlerFunc(s.handleCreateShare)))
	mux.Handle("GET /api/videos/{id}/share", s.requireAuth(http.HandlerFunc(s.handleGetShare)))
	mux.Handle("DELETE /api/videos/{id}/share", s.requireAuth(http.HandlerFunc(s.handleDeleteShare)))
	// Public share routes — the only *data* routes in peeq that bypass OIDC.
	// Gated solely by the opaque token in the path (resolveShare); an unknown,
	// expired, or revoked token is an indistinguishable 404. Stream is
	// watch-only — no ?download.
	mux.Handle("GET /api/s/{token}", tokenRoutes(http.HandlerFunc(s.handleShareVideo)))
	mux.Handle("GET /api/s/{token}/stream", streamRoutes(http.HandlerFunc(s.handleShareStream)))
	mux.Handle("GET /api/s/{token}/thumbnail", tokenRoutes(http.HandlerFunc(s.handleShareThumbnail)))
	mux.Handle("GET /api/s/{token}/subtitles", tokenRoutes(http.HandlerFunc(s.handleShareSubtitles)))
	// The og:image behind a shared link's unfurl — same token gate, no video id.
	mux.Handle("GET /api/s/{token}/card.jpg", tokenRoutes(http.HandlerFunc(s.handleShareCard)))
	// Direct playback: the owner mints a grant here (session-gated)...
	mux.Handle("POST /api/videos/{id}/playback-grant", s.requireAuth(http.HandlerFunc(s.handleCreatePlaybackGrant)))
	// ...and an AirPlay receiver, which sends no cookie, fetches the media here.
	// A separate token namespace from /api/s/ on purpose: holding one kind of
	// token must never reveal the other. Additionally gated on the
	// direct_stream_enabled setting, re-read per request so switching it off
	// kills every outstanding grant immediately.
	mux.Handle("GET /api/p/{token}/stream", streamRoutes(http.HandlerFunc(s.handleGrantStream)))
	// The "now playing" pointer: which video the rail reopens when the URL
	// carries no id. Session-gated like everything else the SPA reads.
	mux.Handle("GET /api/playback", s.requireAuth(http.HandlerFunc(s.handleGetPlaybackState)))
	mux.Handle("PUT /api/playback", s.requireAuth(http.HandlerFunc(s.handlePutPlaybackState)))
	mux.Handle("GET /api/settings", s.requireAuth(http.HandlerFunc(s.handleGetSettings)))
	mux.Handle("PUT /api/settings", s.requireAuth(http.HandlerFunc(s.handlePutSettings)))
	mux.Handle("PUT /api/settings/cookie", s.requireAuth(http.HandlerFunc(s.handlePutSettingsCookie)))
	mux.Handle("GET /api/cookie/health", s.requireAuth(http.HandlerFunc(s.handleCookieHealth)))
	mux.Handle("GET /api/settings/token", s.requireAuth(http.HandlerFunc(s.handleGetAPIToken)))
	mux.Handle("POST /api/settings/token", s.requireAuth(http.HandlerFunc(s.handlePostAPIToken)))
	// The /api/machine surface bypasses OIDC, token-gated for the browser
	// extension. Kept deliberately narrow — a cookie write, nothing that can
	// read the library. /mcp, below, is the other bearer-gated bypass.
	mux.Handle("PUT /api/machine/cookie", s.requireToken(http.HandlerFunc(s.handleMachineCookie)))
	mux.Handle("POST /api/downloads", s.requireAuth(http.HandlerFunc(s.handleDownloadsPost)))
	mux.Handle("GET /api/downloads", s.requireAuth(http.HandlerFunc(s.handleDownloadsList)))
	mux.Handle("GET /api/summaries", s.requireAuth(http.HandlerFunc(s.handleSummariesList)))
	mux.Handle("GET /api/summaries/failed", s.requireAuth(http.HandlerFunc(s.handleSummariesFailedList)))
	mux.Handle("POST /api/summaries/retry-failed", s.requireAuth(http.HandlerFunc(s.handleSummariesRetryFailed)))
	mux.Handle("GET /api/activity", s.requireAuth(http.HandlerFunc(s.handleActivityList)))
	mux.Handle("GET /api/activity/upcoming", s.requireAuth(http.HandlerFunc(s.handleActivityUpcoming)))
	mux.Handle("GET /api/downloads/status", s.requireAuth(http.HandlerFunc(s.handleDownloadsStatus)))
	mux.Handle("POST /api/downloads/{id}/cancel", s.requireAuth(http.HandlerFunc(s.handleDownloadsCancel)))
	mux.Handle("GET /api/downloads/stream", s.requireAuth(http.HandlerFunc(s.handleDownloadsStream)))
	mux.Handle("POST /api/youtube/pause", s.requireAuth(http.HandlerFunc(s.handlePauseYoutube)))
	mux.Handle("POST /api/youtube/resume", s.requireAuth(http.HandlerFunc(s.handleResumeYoutube)))
	mux.Handle("GET /api/ytdlp/version", s.requireAuth(http.HandlerFunc(s.handleYTDLPVersion)))
	mux.Handle("POST /api/ytdlp/update", s.requireAuth(http.HandlerFunc(s.handleYTDLPUpdate)))
	mux.Handle("POST /api/channels", s.requireAuth(http.HandlerFunc(s.handleChannelsPost)))
	mux.Handle("GET /api/channels", s.requireAuth(http.HandlerFunc(s.handleChannelsList)))
	mux.Handle("GET /api/channels/{id}", s.requireAuth(http.HandlerFunc(s.handleChannelDetail)))
	mux.Handle("PUT /api/channels/{id}", s.requireAuth(http.HandlerFunc(s.handleChannelsPut)))
	mux.Handle("DELETE /api/channels/{id}", s.requireAuth(http.HandlerFunc(s.handleChannelsDelete)))
	mux.Handle("GET /api/channels/{id}/keep-reads/impact", s.requireAuth(http.HandlerFunc(s.handleKeepReadsImpact)))
	mux.Handle("GET /api/channels/{id}/storage", s.requireAuth(http.HandlerFunc(s.handleChannelStorage)))
	mux.Handle("PUT /api/channels/{id}/subcategories", s.requireAuth(http.HandlerFunc(s.handlePutChannelSubcategories)))
	mux.Handle("GET /api/subcategories", s.requireAuth(http.HandlerFunc(s.handleListSubcategories)))
	mux.Handle("POST /api/channels/{id}/subscribe", s.requireAuth(http.HandlerFunc(s.handleChannelsSubscribe)))
	mux.Handle("POST /api/channels/{id}/unsubscribe", s.requireAuth(http.HandlerFunc(s.handleChannelsUnsubscribe)))
	mux.Handle("POST /api/channels/{id}/scan", s.requireAuth(http.HandlerFunc(s.handleChannelScan)))
	// The Activity page's "not this one" on a scheduled row. Each also serves as
	// its own undo when given the instant to restore — see
	// schedule_skip_handlers.go.
	mux.Handle("POST /api/channels/{id}/skip-scan", s.requireAuth(http.HandlerFunc(s.handleChannelSkipScan)))
	mux.Handle("POST /api/channels/{id}/skip-meta", s.requireAuth(http.HandlerFunc(s.handleChannelSkipMeta)))
	mux.Handle("GET /api/channels/{id}/avatar", s.requireAuth(http.HandlerFunc(s.handleChannelAvatar)))
	mux.Handle("GET /api/channels/{id}/banner", s.requireAuth(http.HandlerFunc(s.handleChannelBanner)))
	mux.Handle("GET /api/channels/auto-unsubscribed", s.requireAuth(http.HandlerFunc(s.handleChannelsAutoUnsubscribedList)))
	mux.Handle("POST /api/channels/{id}/dismiss-dormant", s.requireAuth(http.HandlerFunc(s.handleChannelsDismissDormant)))
	mux.Handle("POST /api/channels/{id}/resubscribe", s.requireAuth(http.HandlerFunc(s.handleChannelsResubscribe)))
	mux.Handle("POST /api/channels/{id}/refresh", s.requireAuth(http.HandlerFunc(s.handleChannelRefresh)))
	mux.Handle("GET /api/pending", s.requireAuth(http.HandlerFunc(s.handlePendingList)))
	mux.Handle("GET /api/pending/count", s.requireAuth(http.HandlerFunc(s.handlePendingCount)))
	mux.Handle("GET /api/pending/{id}/thumbnail", s.requireAuth(http.HandlerFunc(s.handlePendingThumbnail)))
	mux.Handle("POST /api/pending/{id}/download", s.requireAuth(http.HandlerFunc(s.handlePendingDownload)))
	mux.Handle("POST /api/pending/{id}/ignore", s.requireAuth(http.HandlerFunc(s.handlePendingIgnore)))
	mux.Handle("POST /api/pending/{id}/retry-captions", s.requireAuth(http.HandlerFunc(s.handlePendingRetryCaptions)))
	mux.Handle("GET /api/search", s.requireAuth(http.HandlerFunc(s.handleSearch)))
	// GET, not POST: the browser reads this with fetch+ReadableStream through the
	// shared streamSSE helper, which sends no body.
	mux.Handle("GET /api/search/answer", s.requireAuth(http.HandlerFunc(s.handleAnswer)))
	mux.Handle("POST /api/videos/{id}/reprocess", s.requireAuth(http.HandlerFunc(s.handleReprocess)))
	mux.Handle("POST /api/videos/{id}/fetch-captions", s.requireAuth(http.HandlerFunc(s.handleFetchCaptions)))
	// Bearer-gated like /api/machine but a separate secret: the MCP server, gated on its own
	// static bearer secret (never the extension token) and an Origin check.
	// Reads the library; its one write is add_videos, the Add view's enqueue.
	// Every method lands on it so GET and DELETE
	// get a proper 405.
	if d.MCPToken != "" {
		mux.Handle("/mcp", mcpserver.New(mcpserver.Deps{
			Library:   mcpLibrary{s: s},
			Token:     d.MCPToken,
			PublicURL: d.PublicURL,
			Version:   d.Version,
		}))
	}
	if s.static != nil {
		// More specific than the SPA catch-all, so the share page (and only it)
		// is served with link-preview meta injected; /s/ and /s/a/b still fall
		// through to the SPA unchanged.
		mux.Handle("GET /s/{token}", tokenRoutes(http.HandlerFunc(s.handleShareShell)))
		mux.Handle("/", s.static)
	}

	// Recover inside AccessLog, so a panic's 500 still gets an access line
	// carrying the request id. The security headers go outside Recover: its
	// 500 keeps what the outer middleware set.
	return httpx.MaxBody(maxRequestBody)(httpx.Chain(mux,
		httpx.AccessLog(nil, httpx.AccessLogOptions{ClientIP: clientIP, Path: maskPath, RoutineLevel: slog.LevelInfo}),
		httpx.SecurityHeaders(csp),
		httpx.RecoverWith(nil, httpx.RecoverOptions{Path: maskPath}),
		httpx.CrossOrigin,
	))
}

// requireAuth wraps next with session authentication (kit/auth's Require, no
// group: peeq is single-user, so the only refusal is a 401). It answers peeq's
// JSON error, which the SPA reads. If no sessions are configured at all (a
// wiring bug, not a supported mode) requests are rejected rather than let
// through unauthenticated — requireAuth must never fail open.
func (s *server) requireAuth(next http.Handler) http.Handler {
	if s.sessions == nil {
		return unauthorized
	}
	return s.sessions.Require("", unauthorized)(next)
}

var unauthorized = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteError(w, http.StatusUnauthorized, "unauthorized")
})

// requireToken gates a machine route on the API token. Mirrors requireAuth's
// nil-safety: an unwired middleware rejects rather than opens the route.
func (s *server) requireToken(next http.Handler) http.Handler {
	if s.tokenMW == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			httpx.WriteError(w, http.StatusUnauthorized, "unauthorized")
		})
	}
	return s.tokenMW.RequireToken(next)
}
