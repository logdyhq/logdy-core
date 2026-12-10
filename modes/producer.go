package modes

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
	"github.com/valyala/fastjson"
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

	validJson := fastjson.Validate(line)
	var cs json.RawMessage
	if validJson == nil {
		cs = json.RawMessage(line)
	}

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

	if FallthroughGlobal {
		if mt == models.MessageTypeStdout {
			fmt.Fprintln(os.Stdout, line)
		}
		if mt == models.MessageTypeStderr {
			fmt.Fprintln(os.Stderr, line)
		}
	}

	ch <- models.Message{
		Id:          strconv.FormatInt(time.Now().UnixMicro(), 10),
		Mtype:       mt,
		Content:     line,
		JsonContent: cs,
		IsJson:      validJson == nil,
		BaseMessage: models.BaseMessage{MessageType: "log"},
		Origin:      mo,
		Ts:          ts.UnixMilli(),
	}
}

func ProduceMessageString(ch chan models.Message, line string, mt models.LogType, mo *models.MessageOrigin) {
	ProduceMessageStringTimestamped(ch, line, mt, mo, time.Now())
}
