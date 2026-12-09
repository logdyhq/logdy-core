package utils

import (
	"encoding/json"
	"io"
	"net/http"
	"runtime"

	"github.com/logdyhq/logdy-core/models"
	"github.com/sirupsen/logrus"
)

/*
	const data = {
	      current_version: "0.4.0",
	      current_version_published: "11 Feb 2024",
	      download_link: "https://github.com/logdyhq/logdy-core/releases/tag/v0.3.0",
	      excerpt: "What's new in version 0.4.0"
	    };
*/

// updateURL is the version endpoint. It is a variable so tests can point it at
// a local server instead of the network.
var updateURL = "https://update.logdy.dev"

func checkUpdates(version string) (models.LogdyVersionUpdateResponse, error) {
	update := models.LogdyVersionUpdateResponse{}
	resp, err := http.Get(updateURL + "?version=" + version)
	if err != nil {
		return update, err
	}

	defer resp.Body.Close()
	//Read the response body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return update, err
	}

	err = json.Unmarshal(body, &update)

	return update, err
}

var Reset = "\033[0m"
var Red = "\033[31m"
var Green = "\033[32m"
var Yellow = "\033[33m"

func init() {
	applyTerminalColors(runtime.GOOS)
}

// applyTerminalColors disables ANSI colours on platforms whose console does not
// render them. Split out from init so both branches are testable.
func applyTerminalColors(goos string) {
	if goos != "windows" {
		return
	}

	Reset = ""
	Red = ""
	Green = ""
	Yellow = ""
}

var UpdateVersionChecked = false
var UpdateVersion models.LogdyVersionUpdateResponse

func IsNewVersionAvailable() (models.LogdyVersionUpdateResponse, bool) {
	return UpdateVersion, UpdateVersionChecked
}

func CheckUpdatesAndPrintInfo(currentVersion string) {
	UpdateVersionChecked = true

	update, err := checkUpdates(currentVersion)

	if err != nil {
		Logger.WithField("error", err).Error("Error while checking for Logdy updates")
		return
	}

	options := CompareOptions{
		CheckMajor: true,
		CheckMinor: true,
		CheckPatch: false,
	}

	result, err := CompareSemver(currentVersion, update.CurrentVersion, options)

	if err != nil {
		Logger.WithFields(logrus.Fields{
			"current_version": currentVersion,
			"latest_version":  update.CurrentVersion,
			"error":           err,
		}).Error("There was a problem when comparing versions!")
	}

	if result == 0 {
		Logger.WithFields(logrus.Fields{
			"current_version": currentVersion,
			"latest_version":  update.CurrentVersion,
		}).Debug("No updates detected")
		return
	}

	if result > 0 {
		Logger.WithFields(logrus.Fields{
			"current_version": currentVersion,
			"latest_version":  update.CurrentVersion,
		}).Debug("Seems like you're running a version ahead, good for you!")
		return
	}

	UpdateVersion = update
	UpdateVersion.Checked = true
	UpdateVersion.LocalVersion = currentVersion

	Logger.WithFields(logrus.Fields{
		"response":        update,
		"current_version": currentVersion,
		"latest_version":  update.CurrentVersion,
	}).Debug("New version available")

	Logger.Info(Yellow + "----------------------------------------------------------")
	Logger.Info(Yellow + ">                NEW LOGDY VERSION AVAILABLE              ")
	Logger.Info(Yellow + "> Version: " + update.CurrentVersion)
	Logger.Info(Yellow + "> Date published: " + update.CurrentVersionPublishedAt)
	Logger.Info(Yellow + "> Download: " + update.DownloadLink)
	Logger.Info(Yellow + "> Blog: " + update.BlogLink)

	if update.Excerpt != "" {
		Logger.Info(Yellow + "> " + update.Excerpt)
	}

	Logger.Info(Yellow + "----------------------------------------------------------" + Reset)
}
