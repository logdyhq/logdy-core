package http

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
)

// The copilot's usage ledger: one file under AIDir (usage.json) with a day per
// entry — tokens, completions, the estimated cost (from the instance's
// priceIn/priceOut) and the same tally per instance. It feeds the header's
// "today" line and the --ai-budget daily cap: when today's cost reaches the
// budget, the turn (and compaction) stops before calling the provider.
const (
	aiUsageKeepDays = 31
	aiUsageFileName = "usage.json"
)

// aiUsageTally is one counter set: tokens, the completions they came from and
// the estimated cost in USD.
type aiUsageTally struct {
	Input  int     `json:"input"`
	Output int     `json:"output"`
	Cached int     `json:"cached"`
	Calls  int     `json:"calls"`
	Cost   float64 `json:"cost,omitempty"`
}

type aiUsageDay struct {
	Input  int     `json:"input"`
	Output int     `json:"output"`
	Cached int     `json:"cached"`
	Calls  int     `json:"calls"`
	Cost   float64 `json:"cost,omitempty"`
	// Instances splits the day by instance name.
	Instances map[string]aiUsageTally `json:"instances,omitempty"`
}

type aiUsageFile struct {
	Days map[string]*aiUsageDay `json:"days"`
}

func (s aiStore) usagePath() string { return filepath.Join(s.dir, aiUsageFileName) }

// aiUsageStore is the store for the usage ledger: empty AIDir (a config built
// directly, as in the tests) keeps no ledger at all, so nothing is written to
// the working directory by accident.
func aiUsageStore(config *Config) (aiStore, bool) {
	if config == nil || strings.TrimSpace(config.AIDir) == "" {
		return aiStore{}, false
	}
	return aiStoreFor(config), true
}

func aiTodayKey() string { return time.Now().Format("2006-01-02") }

func (s aiStore) readUsageLocked() aiUsageFile {
	raw, err := os.ReadFile(s.usagePath())
	if err != nil {
		return aiUsageFile{Days: map[string]*aiUsageDay{}}
	}
	var file aiUsageFile
	if json.Unmarshal(raw, &file) != nil || file.Days == nil {
		return aiUsageFile{Days: map[string]*aiUsageDay{}}
	}
	return file
}

// usageToday is today's tally (zero when there is no ledger yet).
func (s aiStore) usageToday() aiUsageDay {
	aiStoreMu.Lock()
	defer aiStoreMu.Unlock()
	file := s.readUsageLocked()
	if day := file.Days[aiTodayKey()]; day != nil {
		return *day
	}
	return aiUsageDay{}
}

func (s aiStore) writeUsageLocked(file aiUsageFile) error {
	if file.Days == nil {
		file.Days = map[string]*aiUsageDay{}
	}
	cutoff := time.Now().AddDate(0, 0, -aiUsageKeepDays)
	for key := range file.Days {
		day, err := time.ParseInLocation("2006-01-02", key, time.Local)
		if err != nil || day.Before(cutoff) {
			delete(file.Days, key)
		}
	}
	raw, err := json.Marshal(file)
	if err != nil {
		return err
	}
	return aiWriteFileAtomic(s.usagePath(), raw)
}

// aiCostOf prices one completion from the instance's priceIn/priceOut (USD per
// million tokens). Instances without prices cost 0 — the tokens are still
// counted, and a budget made only of unpriced instances never triggers.
func aiCostOf(inst AIInstance, usage aiUsage) float64 {
	if inst.PriceIn <= 0 && inst.PriceOut <= 0 {
		return 0
	}
	return float64(usage.Input)/1e6*inst.PriceIn + float64(usage.Output)/1e6*inst.PriceOut
}

// aiRecordUsage adds one completion to today's ledger. Best effort: a read-only
// ai-dir logs a warning instead of failing the turn.
func aiRecordUsage(config *Config, inst AIInstance, usage aiUsage) {
	if usage.Input == 0 && usage.Output == 0 && usage.Cached == 0 {
		return
	}
	store, ok := aiUsageStore(config)
	if !ok {
		return
	}
	cost := aiCostOf(inst, usage)
	key := aiTodayKey()

	aiStoreMu.Lock()
	defer aiStoreMu.Unlock()
	file := store.readUsageLocked()
	day := file.Days[key]
	if day == nil {
		day = &aiUsageDay{}
		file.Days[key] = day
	}
	day.Input += usage.Input
	day.Output += usage.Output
	day.Cached += usage.Cached
	day.Calls++
	day.Cost += cost
	if day.Instances == nil {
		day.Instances = map[string]aiUsageTally{}
	}
	tally := day.Instances[inst.Name]
	tally.Input += usage.Input
	tally.Output += usage.Output
	tally.Cached += usage.Cached
	tally.Calls++
	tally.Cost += cost
	day.Instances[inst.Name] = tally

	if err := store.writeUsageLocked(file); err != nil {
		utils.Logger.WithFields(logrus.Fields{"error": err.Error()}).Warn("could not record the copilot usage")
	}
}

func aiMoney(v float64) string {
	if v >= 1 {
		return strconv.FormatFloat(v, 'f', 2, 64)
	}
	return strconv.FormatFloat(v, 'f', 4, 64)
}

// aiBudgetError is the error a turn (or a compaction) stops with once today's
// spend has reached --ai-budget; nil when there is no budget or it is not
// reached yet.
func aiBudgetError(config *Config) error {
	if config == nil || config.AIBudget <= 0 {
		return nil
	}
	store, ok := aiUsageStore(config)
	if !ok {
		return nil
	}
	spent := store.usageToday().Cost
	if spent < config.AIBudget {
		return nil
	}
	return fmt.Errorf("the copilot's daily budget of $%s is spent (today: $%s) — it resets at midnight; raise --ai-budget to continue", aiMoney(config.AIBudget), aiMoney(spent))
}

// aiUsageInfo is the public half of the ledger: today's numbers and the
// budget. GET api/ai/config carries it so the UI can show the day's spend.
type aiUsageInfo struct {
	Day    string  `json:"day"`
	Input  int     `json:"input"`
	Output int     `json:"output"`
	Cached int     `json:"cached"`
	Calls  int     `json:"calls"`
	Cost   float64 `json:"cost"`
	Budget float64 `json:"budget,omitempty"`
}

func aiUsageInfoFor(config *Config) aiUsageInfo {
	info := aiUsageInfo{Day: aiTodayKey(), Budget: config.AIBudget}
	if store, ok := aiUsageStore(config); ok {
		day := store.usageToday()
		info.Input, info.Output, info.Cached, info.Calls, info.Cost = day.Input, day.Output, day.Cached, day.Calls, day.Cost
	}
	return info
}
