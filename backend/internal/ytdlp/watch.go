package ytdlp

import "context"

// Watch is told about a download's signs of life, so an inactivity timer
// measures yt-dlp going quiet and nothing else. *DeferredTimer is one.
//
// Reset: yt-dlp said something. Every line counts, not only a percentage:
// merging and the chapter rewrite print one line each and then work for as
// long as the file is big, and a timer fed by percentages alone killed a
// finished download there.
//
// Pause: the Runner itself is waiting (the gap before the caption call). That
// silence is not yt-dlp's, and its length is the user's delay setting. The
// next Reset resumes the countdown.
type Watch interface {
	Reset()
	Pause()
}

type watchKey struct{}

// WithWatch marks ctx so Download reports its signs of life to w.
func WithWatch(ctx context.Context, w Watch) context.Context {
	return context.WithValue(ctx, watchKey{}, w)
}

// WatchFrom returns the watch ctx carries, or one that ignores everything.
// Exported for the reason SignalStart is: a fake Runner in another package's
// tests has to be able to report what the real one reports.
func WatchFrom(ctx context.Context) Watch {
	if w, ok := ctx.Value(watchKey{}).(Watch); ok {
		return w
	}
	return noWatch{}
}

type noWatch struct{}

func (noWatch) Reset() {}
func (noWatch) Pause() {}
