package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"gopkg.in/yaml.v3"
)

func requestID(ctx context.Context) string {
	return strings.TrimSpace(requestctx.MetadataFromContext(ctx).RequestID)
}

// CheckSyntax validates newContent for linted extensions, surfacing only
// errors the write introduces. Old content that already failed validation
// suppresses the same-class failure so pre-existing breakage is filtered.
func CheckSyntax(path, oldContent, newContent string) error {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".json":
		oldOK := json.Valid([]byte(oldContent))
		if json.Valid([]byte(newContent)) {
			return nil
		}
		if !oldOK {
			return nil
		}
		var v interface{}
		if err := json.Unmarshal([]byte(newContent), &v); err != nil {
			return fmt.Errorf("json syntax error: %s: %w", TruncateRunes(err.Error(), 300), errJSONSyntaxDetail)
		}
		return errJSONSyntax
	case ".yaml", ".yml":
		var oldV interface{}
		oldErr := yaml.Unmarshal([]byte(oldContent), &oldV)
		var newV interface{}
		if err := yaml.Unmarshal([]byte(newContent), &newV); err != nil {
			if oldErr != nil || (strings.TrimSpace(oldContent) != "" && oldV == nil) {
				return nil
			}
			return fmt.Errorf("yaml syntax error: %s: %w", TruncateRunes(err.Error(), 300), errYAMLSyntaxDetail)
		}
		return nil
	case ".py":
		return checkPythonSyntax(oldContent, newContent)
	case ".toml":
		return nil
	default:
		return nil
	}
}

func checkPythonSyntax(oldContent, newContent string) error {
	newOK := pythonCompiles(newContent)
	if newOK {
		return nil
	}
	if !pythonCompiles(oldContent) && strings.TrimSpace(oldContent) != "" {
		return nil
	}
	// Re-run once to capture the message for the new content.
	msg := pythonCompileError(newContent)
	if msg == "" {
		return errPythonSyntax
	}
	return fmt.Errorf("python syntax error: %s: %w", TruncateRunes(msg, 500), errPythonSyntaxDetail)
}

func pythonCompiles(src string) bool {
	return pythonCompileError(src) == ""
}

func pythonCompileError(src string) string {
	python, err := exec.LookPath("python3")
	if err != nil {
		return ""
	}
	tmp, err := os.CreateTemp("", "oswald-py-*.py")
	if err != nil {
		return ""
	}
	name := tmp.Name()
	defer os.Remove(name)
	if !utf8.ValidString(src) {
		return "invalid UTF-8"
	}
	if _, err := tmp.WriteString(src); err != nil {
		tmp.Close()
		return ""
	}
	tmp.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-m", "py_compile", name)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		return err.Error()
	}
	// Strip the temp filename so the model sees a stable message.
	msg = strings.ReplaceAll(msg, name, "<file>")
	return msg
}

func TruncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}

func secondsToDuration(secs int) (d time.Duration) {
	return time.Duration(secs) * time.Second
}

func appendNote(existing, note string) string {
	if strings.TrimSpace(existing) == "" {
		return note
	}
	return existing + "\n" + note
}
