package desktop

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Allowed is what this Mac lets the program do that started this one and answers for it.
func Allowed() (Allowance, error) {
	if err := load(); err != nil {
		return Allowance{}, err
	}
	return Allowance{Files: filesAllowed(), Control: mac.mayPost()}, nil
}

// Allow has the system ask for one of these. It never asks for the files: the program is only
// put on the list once it has been turned away.
func Allow(what string) error {
	if err := load(); err != nil {
		return err
	}
	switch what {
	case "files":
		filesAllowed()
	case "control":
		askHands()
	default:
		return errors.New("there is nothing to allow by that name")
	}
	return nil
}

// filesAllowed looks whether one of the directories opens that a Mac keeps from every program
// without that consent. Nothing in them is read.
func filesAllowed() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "unknown"
	}
	for _, name := range []string{"Safari", "Mail", "Messages"} {
		dir, err := os.Open(filepath.Join(home, "Library", name)) // #nosec G304 -- one of these three
		if err == nil {
			_, err = dir.Readdirnames(1)
			_ = dir.Close()
		}
		switch {
		case err == nil || errors.Is(err, io.EOF):
			return "given"
		case errors.Is(err, fs.ErrPermission):
			return "missing"
		}
	}
	return "unknown"
}
