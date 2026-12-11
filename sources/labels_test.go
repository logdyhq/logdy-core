package sources

import (
	"testing"

	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderTemplate(t *testing.T) {
	fields := map[string]string{"vhost": "shop", "status": "502"}

	assert.Equal(t, "shop", renderTemplate("{vhost}", fields))
	assert.Equal(t, "web/shop", renderTemplate("web/{vhost}", fields))
	assert.Equal(t, "", renderTemplate("{missing}", fields), "missing fields render empty, not literally")
	assert.Equal(t, "plain", renderTemplate("plain", fields))
	assert.Equal(t, "shop-502", renderTemplate("{vhost}-{status}", fields))
}

func TestMapLevel(t *testing.T) {
	lv := LevelSpec{
		From:    "status",
		Rules:   map[string]string{"5xx": "error", "4xx": "warn", "418": "teapot", "400-499": "warn"},
		Default: "info",
	}

	assert.Equal(t, "info", mapLevel(lv, "200"))
	assert.Equal(t, "error", mapLevel(lv, "502"))
	assert.Equal(t, "warn", mapLevel(lv, "404"))
	assert.Equal(t, "teapot", mapLevel(lv, "418"), "exact match beats the class match")
	assert.Equal(t, "info", mapLevel(lv, ""))
	assert.Equal(t, "info", mapLevel(lv, "abc"), "unparseable values fall to default")

	// Ranges.
	lv2 := LevelSpec{From: "n", Rules: map[string]string{"10-19": "ten-ish"}, Default: "other"}
	assert.Equal(t, "ten-ish", mapLevel(lv2, "15"))
	assert.Equal(t, "other", mapLevel(lv2, "20"))

	// Case-insensitive text levels.
	lv3 := LevelSpec{From: "level", Rules: map[string]string{"warning": "warn", "error": "error"}, Default: "info"}
	assert.Equal(t, "warn", mapLevel(lv3, "WARNING"))

	// Kernel pri modulo.
	lv4 := LevelSpec{From: "pri", Modulo: 8, Rules: map[string]string{"3xx": "error", "6xx": "info"}, Default: "info"}
	assert.Equal(t, "info", mapLevel(lv4, "134"), "134 %% 8 = 6 → info")
	assert.Equal(t, "error", mapLevel(lv4, "11"), "11 %% 8 = 3 → error")
}

func TestLabelerLabels(t *testing.T) {
	l := NewLabeler(MapSpec{
		Source:  "nginx",
		Service: "{host}",
		Level:   LevelSpec{From: "status", Rules: map[string]string{"5xx": "error"}, Default: "info"},
	})

	labs := l.Labels(map[string]string{"host": "api.example.com", "status": "500"})
	assert.Equal(t, "nginx", labs.Source)
	assert.Equal(t, "api.example.com", labs.Service)
	assert.Equal(t, "error", labs.Level)

	labs = l.Labels(map[string]string{"status": "200"})
	assert.Empty(t, labs.Service, "unknown service renders empty")
	assert.Equal(t, "info", labs.Level)

	// Scalar level template form.
	l2 := NewLabeler(MapSpec{Source: "s", Level: LevelSpec{Value: "{level}"}})
	assert.Equal(t, "warning", l2.Labels(map[string]string{"level": "warning"}).Level)
}

func TestLogTypeRouting(t *testing.T) {
	assert.Equal(t, models.MessageTypeStderr, LogType("error"))
	assert.Equal(t, models.MessageTypeStderr, LogType("CRITICAL"))
	assert.Equal(t, models.MessageTypeStdout, LogType("info"))
	assert.Equal(t, models.MessageTypeStdout, LogType(""))
}

func TestLabelsOrigin(t *testing.T) {
	labs := Labels{Source: "pm2", Service: "api", Level: "error"}
	origin := labs.Origin("/home/u/.pm2/logs/api-error.log")

	require.NotNil(t, origin)
	assert.Equal(t, "pm2", origin.Source)
	assert.Equal(t, "api", origin.Service)
	assert.Equal(t, "error", origin.Level)
	assert.Equal(t, "/home/u/.pm2/logs/api-error.log", origin.File)
}

// `from` may name several fields in priority order: a JSON line's own level
// wins, plain lines fall back to the file-name hint.
func TestLevelFromMultipleFields(t *testing.T) {
	l := NewLabeler(MapSpec{
		Source: "pm2",
		Level: LevelSpec{
			From:    "level, stream",
			Rules:   map[string]string{"debug": "debug", "info": "info", "error": "error", "out": "info"},
			Default: "info",
		},
	})

	assert.Equal(t, "debug", l.Labels(map[string]string{"level": "debug", "stream": "out"}).Level,
		"the line's own level wins over the file hint")
	assert.Equal(t, "info", l.Labels(map[string]string{"stream": "out"}).Level,
		"plain lines fall back to the stream hint")
	assert.Equal(t, "error", l.Labels(map[string]string{"stream": "error"}).Level)
	assert.Equal(t, "info", l.Labels(map[string]string{}).Level)
}
