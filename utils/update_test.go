package utils

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func withUpdateServer(t *testing.T, body string, status int) {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	previous := updateURL
	updateURL = server.URL
	t.Cleanup(func() {
		updateURL = previous
		UpdateVersionChecked = false
		UpdateVersion = models.LogdyVersionUpdateResponse{}
	})
}

func TestCheckUpdates(t *testing.T) {
	withUpdateServer(t, `{"current_version":"9.9.9","download_link":"https://example.test"}`, http.StatusOK)

	update, err := checkUpdates("1.0.0")
	require.NoError(t, err)
	assert.Equal(t, "9.9.9", update.CurrentVersion)
	assert.Equal(t, "https://example.test", update.DownloadLink)
}

func TestCheckUpdatesRejectsBrokenBodies(t *testing.T) {
	withUpdateServer(t, `not json`, http.StatusOK)

	_, err := checkUpdates("1.0.0")
	assert.Error(t, err)
}

func TestCheckUpdatesReportsNetworkErrors(t *testing.T) {
	previous := updateURL
	updateURL = "http://127.0.0.1:1"
	t.Cleanup(func() { updateURL = previous })

	_, err := checkUpdates("1.0.0")
	assert.Error(t, err)
}

func TestIsNewVersionAvailable(t *testing.T) {
	previousChecked, previousVersion := UpdateVersionChecked, UpdateVersion
	t.Cleanup(func() {
		UpdateVersionChecked = previousChecked
		UpdateVersion = previousVersion
	})

	UpdateVersion = models.LogdyVersionUpdateResponse{}
	UpdateVersionChecked = false

	update, ok := IsNewVersionAvailable()
	assert.False(t, ok)
	assert.Empty(t, update.CurrentVersion)

	UpdateVersion = models.LogdyVersionUpdateResponse{CurrentVersion: "2.0.0"}
	UpdateVersionChecked = true

	update, ok = IsNewVersionAvailable()
	assert.True(t, ok)
	assert.Equal(t, "2.0.0", update.CurrentVersion)
}

func TestCheckUpdatesAndPrintInfoDetectsANewVersion(t *testing.T) {
	withUpdateServer(t, `{"current_version":"2.0.0","current_version_published":"today","download_link":"x","blog_link":"y","excerpt":"new stuff"}`, http.StatusOK)

	CheckUpdatesAndPrintInfo("1.0.0")

	assert.True(t, UpdateVersionChecked)
	assert.Equal(t, "2.0.0", UpdateVersion.CurrentVersion)
	assert.True(t, UpdateVersion.Checked)
	assert.Equal(t, "1.0.0", UpdateVersion.LocalVersion)
}

func TestCheckUpdatesAndPrintInfoIgnoresTheSameVersion(t *testing.T) {
	withUpdateServer(t, `{"current_version":"1.4.0"}`, http.StatusOK)

	CheckUpdatesAndPrintInfo("1.4.0")

	assert.True(t, UpdateVersionChecked)
	assert.Empty(t, UpdateVersion.CurrentVersion)
}

func TestCheckUpdatesAndPrintInfoToleratesAheadVersions(t *testing.T) {
	withUpdateServer(t, `{"current_version":"1.0.0"}`, http.StatusOK)

	CheckUpdatesAndPrintInfo("2.0.0")

	assert.True(t, UpdateVersionChecked)
	assert.Empty(t, UpdateVersion.CurrentVersion)
}

func TestCheckUpdatesAndPrintInfoSurvivesAMalformedVersion(t *testing.T) {
	withUpdateServer(t, `{"current_version":"not-a-version"}`, http.StatusOK)

	CheckUpdatesAndPrintInfo("1.0.0")

	assert.True(t, UpdateVersionChecked)
}

func TestCheckUpdatesAndPrintInfoSurvivesAnUnreachableServer(t *testing.T) {
	previous := updateURL
	updateURL = "http://127.0.0.1:1"
	t.Cleanup(func() { updateURL = previous })

	CheckUpdatesAndPrintInfo("1.0.0")

	assert.True(t, UpdateVersionChecked, "the check is recorded even when it fails")
	assert.Empty(t, UpdateVersion.CurrentVersion)
}

func TestApplyTerminalColors(t *testing.T) {
	previousReset, previousRed, previousGreen, previousYellow := Reset, Red, Green, Yellow
	t.Cleanup(func() {
		Reset, Red, Green, Yellow = previousReset, previousRed, previousGreen, previousYellow
	})

	Reset, Red, Green, Yellow = "reset", "red", "green", "yellow"

	applyTerminalColors("darwin")
	assert.Equal(t, "reset", Reset)
	assert.Equal(t, "red", Red)

	applyTerminalColors("windows")
	assert.Empty(t, Reset)
	assert.Empty(t, Red)
	assert.Empty(t, Green)
	assert.Empty(t, Yellow)
}
