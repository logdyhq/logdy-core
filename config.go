package main

import (
	"math"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/logdyhq/logdy-core/http"
	"github.com/logdyhq/logdy-core/modes"
	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

type ConfVal interface {
	string | int64 | bool
}

func getConfigValue[T ConfVal](arg ...T) T {
	var zero T

	for _, v := range arg {
		// Check if v is not the zero value of its type
		switch any(v).(type) {
		case string:
			if any(v).(string) != "" {
				return v
			}
		case int64:
			if any(v).(int64) != 0 {
				return v
			}
		case bool:
			// For bool, we consider true as non-zero
			// If you want to treat false as valid too, adjust this condition
			if any(v).(bool) {
				return v
			}
		}
	}

	return zero
}

func getFlagString(name string, cmd *cobra.Command, def bool) string {
	v, _ := cmd.Flags().GetString(name)
	if def {
		return v
	}
	if !def && cmd.Flags().Changed(name) {
		return v
	}
	return ""
}

func getFlagBool(name string, cmd *cobra.Command, def bool) bool {
	v, _ := cmd.Flags().GetBool(name)
	if def {
		return v
	}
	if !def && cmd.Flags().Changed(name) {
		return v
	}
	return false
}

func getFlagInt(name string, cmd *cobra.Command, def bool) int64 {
	v, _ := cmd.Flags().GetInt64(name)
	if def {
		return v
	}
	if !def && cmd.Flags().Changed(name) {
		return v
	}
	return 0
}

// this function controls the precedence of arguments for string values passed:
// 1. cli
// 2. env
// 3. default
func getStringCfgVal(cli, env string, cmd *cobra.Command) string {
	return getConfigValue(getFlagString(cli, cmd, false), os.Getenv(env), getFlagString(cli, cmd, true))
}

// getSizeCfgVal parses a size (bytes, or with a K/M/G suffix) with the usual
// cli > env > default precedence. An unparseable value keeps the fallback so a
// typo cannot leave the buffer unbounded.
func getSizeCfgVal(cli, env string, cmd *cobra.Command, fallback int64) int64 {
	raw := getStringCfgVal(cli, env, cmd)
	if raw == "" {
		return fallback
	}

	size, err := utils.ParseRotateSize(raw)
	if err != nil {
		utils.Logger.WithFields(logrus.Fields{
			"value": raw,
			"error": err,
		}).Warn("Invalid buffer size, using the default")
		return fallback
	}

	return size
}

// this function controls the precedence of arguments for bool values passed:
// 1. cli
// 2. default
func getBoolCfgVal(cli string, cmd *cobra.Command) bool {
	return getConfigValue(getFlagBool(cli, cmd, false), getFlagBool(cli, cmd, true))
}

// this function controls the precedence of arguments for int values passed:
// 1. cli
// 2. default
func getIntCfgVal(cli string, cmd *cobra.Command) int64 {
	return getConfigValue(getFlagInt(cli, cmd, false), getFlagInt(cli, cmd, true))
}

// getFloatCfgVal reads a non-negative float flag with the usual cli > env >
// default precedence. An unparseable value keeps the fallback (a typo must not
// silently change a limit).
func getFloatCfgVal(cli, env string, cmd *cobra.Command, fallback float64) float64 {
	raw := strings.TrimSpace(getStringCfgVal(cli, env, cmd))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		utils.Logger.WithFields(logrus.Fields{"value": raw}).Warn("Invalid " + cli + ", using the default")
		return fallback
	}
	return v
}

// getSourceShareCfgVal reads --max-source-share (env LOGDY_MAX_SOURCE_SHARE):
// a fraction in (0, 1]. Anything else keeps the default so a typo cannot
// silently disable the per-source limits.
func getSourceShareCfgVal(cmd *cobra.Command, env string) float64 {
	raw := getStringCfgVal("max-source-share", env, cmd)
	if raw == "" {
		return http.DEFAULT_SOURCE_SHARE
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v <= 0 || v > 1 {
		utils.Logger.WithFields(logrus.Fields{"value": raw}).
			Warn("Invalid max-source-share, using the default")
		return http.DEFAULT_SOURCE_SHARE
	}
	return v
}

// getSourceMaxLinesCfgVal reads --source-max-lines (env LOGDY_SOURCE_MAX_LINES).
// 0 (the default) means unlimited.
func getSourceMaxLinesCfgVal(cmd *cobra.Command, env string) int64 {
	raw := getStringCfgVal("source-max-lines", env, cmd)
	if raw == "" || raw == "0" {
		return http.DEFAULT_SOURCE_MAX_LINES
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		utils.Logger.WithFields(logrus.Fields{"value": raw}).
			Warn("Invalid source-max-lines, using the default")
		return http.DEFAULT_SOURCE_MAX_LINES
	}
	return v
}

// getSourceMaxAgeCfgVal reads --source-max-age (env LOGDY_SOURCE_MAX_AGE): a Go
// duration with an optional day suffix ("30d", "720h"). Anything else keeps
// the default.
func getSourceMaxAgeCfgVal(cmd *cobra.Command, env string) time.Duration {
	raw := getStringCfgVal("source-max-age", env, cmd)
	if raw == "" {
		return http.DEFAULT_SOURCE_MAX_AGE
	}
	if d, ok := parseAgeDuration(raw); ok {
		return d
	}
	utils.Logger.WithFields(logrus.Fields{"value": raw}).
		Warn("Invalid source-max-age, using the default")
	return http.DEFAULT_SOURCE_MAX_AGE
}

// getReaperIdleCfgVal reads --source-reaper-idle (env
// LOGDY_SOURCE_REAPER_IDLE): how long the buffer waits without a data read
// before the reaper clears it. Anything unparseable keeps the default.
func getReaperIdleCfgVal(cmd *cobra.Command, env string) time.Duration {
	raw := getStringCfgVal("source-reaper-idle", env, cmd)
	if raw == "" {
		return http.DEFAULT_REAPER_IDLE
	}
	if d, ok := parseAgeDuration(raw); ok {
		return d
	}
	utils.Logger.WithFields(logrus.Fields{"value": raw}).
		Warn("Invalid source-reaper-idle, using the default")
	return http.DEFAULT_REAPER_IDLE
}

// parseAgeDuration parses "30d", "12h", "45m" or a plain Go duration;
// "0" means no limit.
func parseAgeDuration(raw string) (time.Duration, bool) {
	if raw == "0" {
		return 0, true
	}
	if n, err := strconv.ParseFloat(raw[:len(raw)-1], 64); err == nil && len(raw) > 1 {
		switch raw[len(raw)-1] {
		case 'd', 'D':
			return time.Duration(n * float64(24*time.Hour)), true
		case 'h', 'H':
			return time.Duration(n * float64(time.Hour)), true
		case 'm', 'M':
			return time.Duration(n * float64(time.Minute)), true
		case 's', 'S':
			return time.Duration(n * float64(time.Second)), true
		}
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, false
	}
	return d, true
}

func parseConfig(cmd *cobra.Command) {
	config = &http.Config{
		HttpPathPrefix: "",
	}

	const prefix = "LOGDY_"

	config.ServerPort = getStringCfgVal("port", prefix+"PORT", cmd)
	config.ServerIp = getStringCfgVal("ui-ip", prefix+"UI_IP", cmd)
	config.UiPass = getStringCfgVal("ui-pass", prefix+"UI_PASS", cmd)
	config.UiTitle = getStringCfgVal("ui-title", prefix+"UI_TITLE", cmd)
	config.ConfigFilePath = getStringCfgVal("config", prefix+"CONFIG", cmd)
	config.AppendToFile = getStringCfgVal("append-to-file", prefix+"APPEND_TO_FILE", cmd)
	config.AppendToFileRotateMaxSize = getStringCfgVal("rotate-file-size", prefix+"ROTATE_FILE_SIZE", cmd)
	config.ApiKey = getStringCfgVal("api-key", prefix+"API_KEY", cmd)
	if rawAI := getStringCfgVal("ai-instances", prefix+"AI_INSTANCES", cmd); rawAI != "" {
		instances, err := http.ParseAIInstances(rawAI)
		if err != nil {
			utils.Logger.WithFields(logrus.Fields{"error": err.Error()}).Warn("Invalid ai-instances, the copilot is disabled")
		} else {
			config.AIInstances = instances
		}
	}
	if origins := getStringCfgVal("cors-origin", prefix+"CORS_ORIGIN", cmd); origins != "" {
		for _, origin := range strings.Split(origins, ",") {
			if origin = strings.TrimSpace(origin); origin != "" {
				config.AllowedOrigins = append(config.AllowedOrigins, origin)
			}
		}
	}
	config.HttpPathPrefix = getStringCfgVal("ui-path", prefix+"UI_PATH", cmd)

	config.BulkWindowMs = getIntCfgVal("bulk-window", cmd)
	config.MaxMessageCount = getIntCfgVal("max-message-count", cmd)
	config.GoGC = int(getIntCfgVal("gogc", cmd))
	if config.GoGC > 0 {
		// the buffer is long-lived memory; a lower target trades GC CPU
		// during loads for much less idle heap slack
		debug.SetGCPercent(config.GoGC)
	}
	config.BufferBytes = getSizeCfgVal("buffer-size", prefix+"BUFFER_SIZE", cmd, http.DEFAULT_BUFFER_BYTES)
	config.MaxSourceShare = getSourceShareCfgVal(cmd, prefix+"MAX_SOURCE_SHARE")
	config.MaxSourceLines = getSourceMaxLinesCfgVal(cmd, prefix+"SOURCE_MAX_LINES")
	config.MaxSourceAge = getSourceMaxAgeCfgVal(cmd, prefix+"SOURCE_MAX_AGE")
	config.Reaper = getBoolCfgVal("source-reaper", cmd)
	config.ReaperIdle = getReaperIdleCfgVal(cmd, prefix+"SOURCE_REAPER_IDLE")
	config.ContentDir = getStringCfgVal("content-dir", prefix+"CONTENT_DIR", cmd)
	config.AIDir = getStringCfgVal("ai-dir", prefix+"AI_DIR", cmd)
	config.AIMemory = getBoolCfgVal("ai-memory", cmd)
	config.AISessions = getBoolCfgVal("ai-sessions", cmd)
	if rawRedact := getStringCfgVal("ai-redact", prefix+"AI_REDACT", cmd); rawRedact != "" {
		rules, err := http.ParseAIRedact(rawRedact)
		if err != nil {
			utils.Logger.WithFields(logrus.Fields{"error": err.Error()}).Warn("Invalid ai-redact, redaction is disabled")
		} else {
			config.AIRedact = rules
		}
	}
	config.AIBudget = getFloatCfgVal("ai-budget", prefix+"AI_BUDGET", cmd, 0)

	config.AppendToFileRaw = getBoolCfgVal("append-to-file-raw", cmd)
	config.AnalyticsDisabled = getBoolCfgVal("no-analytics", cmd)
	config.Pprof = getBoolCfgVal("pprof", cmd)
	modes.FallthroughGlobal = getBoolCfgVal("fallthrough", cmd)
	modes.DisableANSICodeStripping = getBoolCfgVal("disable-ansi-code-stripping", cmd)
}
