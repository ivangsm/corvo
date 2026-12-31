package cli

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/ivangsm/corvo/internal/client"
	"github.com/ivangsm/corvo/internal/docssync"
	"github.com/ivangsm/corvo/internal/projectconfig"
	"github.com/ivangsm/corvo/internal/work"
)

const initUsage = `Usage: corvo init [flags]

Initializes the current repository in Corvo in one step:
  - resolves the workspace and creates or reuses the project;
  - writes .corvo/project.json so every Corvo client auto-detects the project;
  - syncs repository documentation into project memories.

Flags:
  --root DIR             Repository directory (default: current directory)
  --workspace ID|NAME    Workspace selector; creates it by name when absent.
                         Optional when the organization has a single workspace.
  --name NAME            Project name (default: repository directory name)
  --description TEXT     Description used when creating the project
  --skip-docs            Do not run docs sync (--apply)
`

type initResult struct {
	WorkspaceID   string           `json:"workspace_id,omitempty"`
	WorkspaceName string           `json:"workspace_name,omitempty"`
	WorkspaceNew  bool             `json:"workspace_created,omitempty"`
	ProjectID     string           `json:"project_id"`
	ProjectName   string           `json:"project_name"`
	ProjectNew    bool             `json:"project_created"`
	Binding       string           `json:"binding"`
	Docs          *docssync.Report `json:"docs,omitempty"`
}

func (r *runner) cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	rootFlag := fs.String("root", "", "repository directory")
	workspaceFlag := fs.String("workspace", "", "workspace ID or name")
	nameFlag := fs.String("name", "", "project name")
	descriptionFlag := fs.String("description", "", "project description")
	skipDocs := fs.Bool("skip-docs", false, "skip docs sync apply")
	if err := parseFlags(fs, args, initUsage); err != nil {
		return err
	}
	workspaceSet := wasSet(fs, "workspace")
	nameSet := wasSet(fs, "name")
	descriptionSet := wasSet(fs, "description")

	root := strings.TrimSpace(*rootFlag)
	if root == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("resolve current directory: %w", err)
		}
		root = cwd
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolve root: %w", err)
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return fmt.Errorf("stat root: %w", err)
	}
	if !info.IsDir() {
		return usagef(initUsage, "--root must be a directory")
	}
	repoRoot, err := projectconfig.RepoRoot(absRoot)
	if err != nil {
		return err
	}
	projectName := strings.TrimSpace(*nameFlag)
	if projectName == "" {
		projectName = filepath.Base(repoRoot)
	}
	if projectName == "" || projectName == "." || projectName == string(filepath.Separator) {
		return usagef(initUsage, "could not derive project name; pass --name")
	}

	binding, bindingPath, found, err := projectconfig.Find(repoRoot)
	if err != nil {
		return err
	}
	if found && (workspaceSet || nameSet || descriptionSet) {
		return usagef(initUsage, "existing binding %s already configures project %s; --workspace, --name, and --description cannot be combined with an existing binding (remove the binding to reinitialize)", bindingPath, binding.ProjectID)
	}

	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}

	result := initResult{
		ProjectName: projectName,
		Binding:     bindingPath,
	}
	if found {
		project, workspace, err := r.validateExistingInitBinding(cl, binding, bindingPath)
		if err != nil {
			return err
		}
		result.ProjectID = binding.ProjectID
		result.ProjectName = mapString(project, "name")
		result.WorkspaceID = mapString(workspace, "id")
		result.WorkspaceName = mapString(workspace, "name")
	} else {
		workspaceID, workspaceName, workspaceNew, err := r.resolveInitWorkspace(cl, strings.TrimSpace(*workspaceFlag))
		if err != nil {
			return err
		}
		result.WorkspaceID = workspaceID
		result.WorkspaceName = workspaceName
		result.WorkspaceNew = workspaceNew

		projectID, resolvedProjectName, projectNew, err := r.resolveInitProject(cl, workspaceID, projectName, strings.TrimSpace(*descriptionFlag))
		if err != nil {
			if workspaceNew {
				return fmt.Errorf("workspace %q (%s) was created, but project setup failed: %w", workspaceName, workspaceID, err)
			}
			return err
		}
		result.ProjectID = projectID
		result.ProjectName = resolvedProjectName
		result.ProjectNew = projectNew

		bindingPath, err = projectconfig.Write(repoRoot, projectconfig.Binding{
			ProjectID:   projectID,
			WorkspaceID: workspaceID,
		})
		if err != nil {
			return fmt.Errorf("project %q (%s, created=%t) in workspace %q (%s) was configured remotely, but writing binding %s failed: %w",
				result.ProjectName, result.ProjectID, result.ProjectNew, result.WorkspaceName, result.WorkspaceID, projectconfig.Path(repoRoot), err)
		}
		result.Binding = bindingPath
	}

	if err := r.ensureInitWorkflow(cl, result.ProjectID); err != nil {
		return fmt.Errorf("project %q (%s) is configured (binding: %s), but workflow setup failed: %w",
			result.ProjectName, result.ProjectID, result.Binding, err)
	}

	if !*skipDocs {
		report, err := docssync.Sync(r.ctx, cl, docssync.Options{
			ProjectID: result.ProjectID,
			Root:      repoRoot,
			Apply:     true,
		})
		if err != nil {
			return fmt.Errorf("project %q (%s) is configured (binding: %s), but documentation sync failed: %w",
				result.ProjectName, result.ProjectID, result.Binding, err)
		}
		result.Docs = &report
	}
	return r.writeJSON(result)
}

func (r *runner) ensureInitWorkflow(cl *client.Client, projectID string) error {
	if _, err := cl.GetWorkflow(r.ctx, projectID); err == nil {
		return nil
	} else {
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
			return err
		}
	}
	_, err := cl.UpsertWorkflow(r.ctx, projectID, map[string]any{
		"name":       work.DefaultWorkflowName,
		"definition": work.DefaultWorkflowDefinition(),
	})
	return err
}

func (r *runner) validateExistingInitBinding(cl *client.Client, binding projectconfig.Binding, bindingPath string) (map[string]any, map[string]any, error) {
	workspaces, err := cl.ListWorkspaces(r.ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("validate binding %s: list workspaces: %w", bindingPath, err)
	}
	projects, err := cl.ListProjects(r.ctx, "")
	if err != nil {
		return nil, nil, fmt.Errorf("validate binding %s: list projects: %w", bindingPath, err)
	}
	var project map[string]any
	for _, candidate := range projects {
		if mapString(candidate, "id") == binding.ProjectID {
			project = candidate
			break
		}
	}
	if project == nil {
		return nil, nil, fmt.Errorf("binding %s references project %q which was not found in this organization; remove the binding and run corvo init again", bindingPath, binding.ProjectID)
	}
	projectName := mapString(project, "name")
	if projectName == "" {
		return nil, nil, fmt.Errorf("binding %s project %q metadata is missing name", bindingPath, binding.ProjectID)
	}
	workspaceID := mapString(project, "workspace_id")
	if workspaceID == "" {
		return nil, nil, fmt.Errorf("binding %s project %q metadata is missing workspace_id", bindingPath, binding.ProjectID)
	}
	if binding.WorkspaceID != "" && binding.WorkspaceID != workspaceID {
		return nil, nil, fmt.Errorf("binding %s workspace_id %q does not match project %q workspace %q; remove the binding and run corvo init again", bindingPath, binding.WorkspaceID, binding.ProjectID, workspaceID)
	}
	var workspace map[string]any
	for _, candidate := range workspaces {
		if mapString(candidate, "id") == workspaceID {
			workspace = candidate
			break
		}
	}
	if workspace == nil || mapString(workspace, "name") == "" {
		return nil, nil, fmt.Errorf("binding %s project %q references workspace %q which was not found in this organization", bindingPath, binding.ProjectID, workspaceID)
	}
	return project, workspace, nil
}

func (r *runner) resolveInitWorkspace(cl *client.Client, selector string) (string, string, bool, error) {
	workspaces, err := cl.ListWorkspaces(r.ctx, nil)
	if err != nil {
		return "", "", false, err
	}
	if selector != "" {
		for _, ws := range workspaces {
			id := mapString(ws, "id")
			name := mapString(ws, "name")
			if strings.EqualFold(id, selector) || strings.EqualFold(name, selector) {
				return id, name, false, nil
			}
		}
		if strings.HasPrefix(selector, "wsp_") {
			return "", "", false, fmt.Errorf("workspace %q not found", selector)
		}
		created, err := cl.CreateWorkspace(r.ctx, selector)
		if err != nil {
			return "", "", false, err
		}
		id := mapString(created, "id")
		if id == "" {
			return "", "", false, fmt.Errorf("workspace creation returned no id")
		}
		return id, mapString(created, "name"), true, nil
	}
	if len(workspaces) == 1 {
		return mapString(workspaces[0], "id"), mapString(workspaces[0], "name"), false, nil
	}
	if len(workspaces) == 0 {
		created, err := cl.CreateWorkspace(r.ctx, "Default")
		if err != nil {
			return "", "", false, err
		}
		id := mapString(created, "id")
		if id == "" {
			return "", "", false, fmt.Errorf("workspace creation returned no id")
		}
		return id, mapString(created, "name"), true, nil
	}
	choices := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		choices = append(choices, fmt.Sprintf("%s (%s)", mapString(ws, "name"), mapString(ws, "id")))
	}
	return "", "", false, usagef(initUsage, "multiple workspaces exist; pass --workspace ID|NAME (choices: %s)", strings.Join(choices, ", "))
}

func (r *runner) resolveInitProject(cl *client.Client, workspaceID, name, description string) (string, string, bool, error) {
	projects, err := cl.ListProjects(r.ctx, workspaceID)
	if err != nil {
		return "", "", false, err
	}
	for _, project := range projects {
		if strings.EqualFold(strings.TrimSpace(mapString(project, "name")), name) {
			id := mapString(project, "id")
			if id != "" {
				return id, mapString(project, "name"), false, nil
			}
		}
	}
	created, err := cl.CreateProject(r.ctx, workspaceID, name, description)
	if err != nil {
		return "", "", false, err
	}
	id := mapString(created, "id")
	if id == "" {
		return "", "", false, fmt.Errorf("project creation returned no id")
	}
	return id, mapString(created, "name"), true, nil
}

func mapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if value, ok := m[key]; ok {
		if str, ok := value.(string); ok {
			return strings.TrimSpace(str)
		}
	}
	return ""
}
