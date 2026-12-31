package native

import (
	"github.com/134ARG/xkvm/internal/videostream"
	"github.com/rs/zerolog"
)

var (
	videoFrameChan = make(chan videostream.Frame)
	videoStateChan = make(chan VideoState, 1)
	logChan        = make(chan nativeLogMessage)
)

func handleLogChan() {
	for {
		entry := <-logChan
		l := nativeLogger.With().
			Str("file", entry.File).
			Str("func", entry.FuncName).
			Int("line", entry.Line).
			Logger()

		switch entry.Level {
		case zerolog.DebugLevel:
			l.Debug().Msg(entry.Message)
		case zerolog.InfoLevel:
			l.Info().Msg(entry.Message)
		case zerolog.WarnLevel:
			l.Warn().Msg(entry.Message)
		case zerolog.ErrorLevel:
			l.Error().Msg(entry.Message)
		case zerolog.PanicLevel:
			l.Panic().Msg(entry.Message)
		case zerolog.FatalLevel:
			l.Fatal().Msg(entry.Message)
		case zerolog.TraceLevel:
			l.Trace().Msg(entry.Message)
		case zerolog.NoLevel:
			l.Info().Msg(entry.Message)
		default:
			l.Info().Msg(entry.Message)
		}
	}
}
