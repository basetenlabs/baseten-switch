package gateway

import (
	"encoding/json"
	"path"
	"strings"
)

// A pending Read is not evidence of file contents. Correlate only a full,
// successful Read of the exact same path. Never inspect the local filesystem.
func readTarget(input json.RawMessage) (string, bool) {
	var args struct {
		FilePath             string `json:"file_path"`
		Path                 string
		Offset, Limit, Pages json.RawMessage
	}
	if json.Unmarshal(input, &args) != nil {
		return "", false
	}
	if args.FilePath == "" {
		args.FilePath = args.Path
	}
	if args.FilePath == "" {
		return "", false
	}
	return path.Clean(args.FilePath), args.Offset == nil && args.Limit == nil && args.Pages == nil
}

// Recognize direct runs and simple interpreter commands, including a run
// after "cd ... &&". A filename passed to cat or grep is not a script run.
// This is a check on literal paths. It does not expand shell expressions.
func runsPendingRead(command string, reads map[string]bool) bool {
	atCommand := true
	for command != "" {
		command = strings.TrimLeft(command, " \t\r")
		if command == "" {
			break
		}
		if strings.ContainsRune(";&|\n()", rune(command[0])) {
			atCommand = true
			command = command[1:]
			continue
		}
		var word string
		if command[0] == '\'' || command[0] == '"' {
			word, command, _ = strings.Cut(command[1:], command[:1])
		} else if i := strings.IndexAny(command, " \t\r\n;&|()<>"); i >= 0 {
			word, command = command[:i], command[i:]
			if i == 0 { // Redirection operator.
				command = command[1:]
				continue
			}
		} else {
			word, command = command, ""
		}
		if !atCommand || word == "" || strings.HasPrefix(word, "-") {
			continue
		}
		if key, _, ok := strings.Cut(word, "="); ok && !strings.Contains(key, "/") {
			continue
		}
		script := path.Clean(word)
		for file, complete := range reads {
			if complete {
				continue
			}
			// Read often has an absolute path and Bash uses ./script.
			if file == script || path.IsAbs(file) != path.IsAbs(script) &&
				(strings.HasSuffix(file, "/"+script) || strings.HasSuffix(script, "/"+file)) {
				return true
			}
		}
		switch path.Base(script) {
		case ".", "source", "env", "exec", "sh", "bash", "zsh", "dash", "python", "python3", "node", "ruby", "perl":
			continue
		}
		atCommand = false
	}
	return false
}
