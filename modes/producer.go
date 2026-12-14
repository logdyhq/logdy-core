package modes

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
	"unsafe"

	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
)

var FallthroughGlobal = false
var DisableANSICodeStripping = false

// TimestampField is the optional JSON field a line can carry to say when the
// event happened, in milliseconds since the epoch.
//
// The process stamps every record with its arrival time, which is right for live
// logs and wrong for generated or replayed ones: a seeded dev dataset has to look
// like the past two months, not like the moment it was read. The name is explicit
// so an ordinary log field called "ts" is never mistaken for it.
const TimestampField = "_logdy_ts"

// tsFromLine returns the timestamp a line asks for, if it carries one.
func tsFromLine(line string) (time.Time, bool) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &payload); err != nil {
		return time.Time{}, false
	}

	raw, ok := payload[TimestampField]
	if !ok {
		return time.Time{}, false
	}

	var millis int64
	if err := json.Unmarshal(raw, &millis); err != nil || millis <= 0 {
		return time.Time{}, false
	}

	return time.UnixMilli(millis), true
}

func ProduceMessageStringTimestamped(ch chan models.Message, line string, mt models.LogType, mo *models.MessageOrigin, ts time.Time) {
	if !DisableANSICodeStripping {
		line = utils.StripAnsi(line)
	}

	if fromLine, ok := tsFromLine(line); ok {
		ts = fromLine
	}

	produceLine(ch, line, mt, mo, ts, models.ContentRef{})
}

// ProduceMessageParsedLine produces a line the sources pipeline already
// parsed: the timestamp is the parsed one (no second JSON decode of the
// whole line) and the per-line debug entry is skipped. That re-decode was
// ~2.5KB of garbage per line — a parsed line should not be parsed twice.
func ProduceMessageParsedLine(ch chan models.Message, line string, mt models.LogType, mo *models.MessageOrigin, ts time.Time, ref models.ContentRef) {
	if !DisableANSICodeStripping {
		line = utils.StripAnsi(line)
	}

	produceLine(ch, line, mt, mo, ts, ref)
}

// looksLikeJSON is the ingest's JSON test: the line opens like a JSON
// container. The sources are trusted, so no parse is spent proving the whole
// line valid — a malformed one yields what the byte readers can extract, and
// the delivery path (not the ingest) guards what it puts on the wire.
func looksLikeJSON(line string) bool {
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ', '\t', '\n', '\r':
			continue
		case '{', '[':
			return true
		default:
			return false
		}
	}
	return false
}

func produceLine(ch chan models.Message, line string, mt models.LogType, mo *models.MessageOrigin, ts time.Time, ref models.ContentRef) {
	validJSON := looksLikeJSON(line)
	var cs json.RawMessage
	if validJSON {
		// the payload is the content itself: a read-only view (nobody writes
		// through the payload), not a second copy of the line
		cs = unsafe.Slice(unsafe.StringData(line), len(line))
	}

	// the fields map and truncation cost per line even when the level is
	// disabled (logrus builds the entry first)
	if utils.Logger.IsLevelEnabled(logrus.DebugLevel) {
		fields := logrus.Fields{
			"line": utils.Trunc(line, 45),
		}
		if mo != nil {
			if mo.Port != "" {
				fields["origin_port"] = mo.Port
			}
			if mo.File != "" {
				fields["origin_file"] = mo.File
			}
		}
		utils.Logger.WithFields(fields).Debug("Producing message")
	}

	if FallthroughGlobal {
		if mt == models.MessageTypeStdout {
			fmt.Fprintln(os.Stdout, line)
		}
		if mt == models.MessageTypeStderr {
			fmt.Fprintln(os.Stderr, line)
		}
	}

	ch <- models.Message{
		ContentRef:  ref,
		IdMicros:    time.Now().UnixMicro(),
		Mtype:       mt,
		Content:     line,
		JsonContent: cs,
		IsJson:      validJSON,
		BaseMessage: models.BaseMessage{MessageType: "log"},
		Origin:      mo,
		Ts:          ts.UnixMilli(),
	}
}

func ProduceMessageString(ch chan models.Message, line string, mt models.LogType, mo *models.MessageOrigin) {
	ProduceMessageStringTimestamped(ch, line, mt, mo, time.Now())
}
