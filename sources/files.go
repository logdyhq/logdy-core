package sources

import (
	"os"
	"path/filepath"
	"strings"
)

// FilesSource is the source name for the files named on the command line:
//
//	logdy service /var/log/app.log "/opt/logs/*.log"
//
// It is not a built-in: the descriptor is built from the arguments, so the
// Sources panel lists exactly the locations the user asked for — with their
// sizes and dates — and loading one goes through the same columns wizard as
// any other source. Files named here override a descriptor called `files`
// from /etc/logdy/sources.d.
const FilesSource = "files"

// FilesDescriptor builds the descriptor for the file locations given on the
// command line. Each argument may be a file, a glob or a directory (every file
// directly inside it, not recursive). The files are read from the beginning
// and followed; a line that parses as JSON carries its fields, anything else
// is kept as text.
func FilesDescriptor(args []string) (*Descriptor, error) {
	paths := make([]string, 0, len(args))
	seen := map[string]bool{}

	for _, arg := range args {
		arg = strings.TrimSpace(arg)
		if arg == "" {
			continue
		}
		// A directory means "every file in it": the glob would otherwise match
		// the directory itself, which is not readable as a log.
		if info, err := os.Stat(expandPath(arg)); err == nil && info.IsDir() {
			arg = filepath.Join(arg, "*")
		}
		if seen[arg] {
			continue
		}
		seen[arg] = true
		paths = append(paths, arg)
	}

	if len(paths) == 0 {
		return nil, nil
	}

	d := &Descriptor{
		Source:      FilesSource,
		Description: "Files given on the command line",
		Tier:        "P0",
		Read:        ReadSpec{Type: ReadTail, Paths: paths, FullRead: true},
		Parse:       ParseSpec{Type: ParseJSON},
		Map:         MapSpec{Source: FilesSource},
		List:        ListSpec{Files: paths},
	}
	for _, p := range paths {
		// A glob probe covers an exact path too (one match); a path that
		// matches nothing leaves the source unmatched instead of reading a
		// typo forever.
		d.Detect = append(d.Detect, Probe{Glob: p})
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}

	return d, nil
}

// FilesWithoutMatches reports the paths from a FilesDescriptor that resolve to
// no file at all — a typo or a permission nothing else would report, because
// the detection report only lists matched sources.
func FilesWithoutMatches(d *Descriptor) []string {
	var missing []string
	if d == nil {
		return missing
	}
	for _, p := range d.Read.Paths {
		matches, err := filepath.Glob(expandPath(p))
		if err != nil || len(matches) == 0 {
			missing = append(missing, p)
		}
	}

	return missing
}
