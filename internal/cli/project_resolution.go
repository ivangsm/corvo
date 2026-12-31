package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ivangsm/corvo/internal/projectconfig"
)

// resolveProjectID resolves the active project with this precedence:
// explicit flag, explicit process environment, nearest .corvo/project.json,
// and finally the global opencode.env fallback.
func (r *runner) resolveProjectID(flagValue string) (string, error) {
	value, _, err := r.resolveProjectIDWithSource(flagValue, "")
	return value, err
}

func (r *runner) resolveProjectIDWithSource(flagValue, cwd string) (string, string, error) {
	if value := strings.TrimSpace(flagValue); value != "" {
		return value, "flag", nil
	}
	if value := strings.TrimSpace(r.getenv("CORVO_PROJECT_ID")); value != "" {
		return value, "env", nil
	}
	if strings.TrimSpace(cwd) == "" {
		if strings.TrimSpace(r.cwd) != "" {
			cwd = r.cwd
		} else {
			var err error
			cwd, err = os.Getwd()
			if err != nil {
				cwd = ""
			}
		}
	}
	if cwd != "" {
		binding, path, ok, findErr := projectconfig.Find(cwd)
		if findErr != nil {
			return "", "", &usageError{msg: fmt.Sprintf("invalid project binding %s: %v", path, findErr)}
		}
		if ok {
			return binding.ProjectID, "repo", nil
		}
	}
	// Only use the global opencode.env fallback outside a git repository;
	// inside an unbound repository fail closed instead of leaking another
	// project's memory and tasks.
	if cwd != "" {
		if root, err := projectconfig.RepoRoot(cwd); err == nil {
			if _, statErr := os.Lstat(filepath.Join(root, ".git")); statErr == nil {
				return "", "none", nil
			}
		}
	}
	if r.fileEnv != nil {
		if value := strings.TrimSpace(r.fileEnv["CORVO_PROJECT_ID"]); value != "" {
			return value, "config", nil
		}
	}
	return "", "none", nil
}

func (r *runner) requireProject(usage string, project *string) error {
	resolved, err := r.resolveProjectID(*project)
	if err != nil {
		return err
	}
	if resolved == "" {
		return usagef(usage, "missing required flag --project (run `corvo init` in the repository to create .corvo/project.json)")
	}
	*project = resolved
	return nil
}
