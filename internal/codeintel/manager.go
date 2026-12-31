package codeintel

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type startCall struct {
	done chan struct{}
	err  error
	gen  uint64
}

// Manager owns lazily started language-server clients keyed by language and
// workspace root. It is safe for concurrent use.
type Manager struct {
	mu          sync.Mutex
	generation  uint64
	clients     map[string]*Client
	starting    map[string]*startCall
	installMu   map[string]*sync.Mutex
	cacheDir    string
	getenv      func(string) string
	autoInstall bool
}

// NewManager creates a manager. A blank cacheDir uses CORVO_LSP_CACHE_DIR or
// the OS user cache directory.
func NewManager(cacheDir string, getenv func(string) string) *Manager {
	if getenv == nil {
		getenv = os.Getenv
	}
	if strings.TrimSpace(cacheDir) == "" {
		cacheDir = cacheDirFromEnv(getenv)
	}
	return &Manager{
		clients:     map[string]*Client{},
		starting:    map[string]*startCall{},
		installMu:   map[string]*sync.Mutex{},
		cacheDir:    cacheDir,
		getenv:      getenv,
		autoInstall: autoInstallEnabled(getenv),
	}
}

var (
	defaultManagerOnce sync.Once
	defaultManager     *Manager
)

// Default returns the process-wide manager used by MCP and CLI code tools.
func Default() *Manager {
	defaultManagerOnce.Do(func() {
		defaultManager = NewManager("", os.Getenv)
	})
	return defaultManager
}

// Shutdown closes every running language server.
func (m *Manager) Shutdown(ctx context.Context) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.generation++
	clients := make([]*Client, 0, len(m.clients))
	for _, c := range m.clients {
		clients = append(clients, c)
	}
	m.clients = map[string]*Client{}
	m.mu.Unlock()
	for _, c := range clients {
		_ = c.Close(ctx)
	}
}

func (m *Manager) installLock(lang string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock := m.installMu[lang]
	if lock == nil {
		lock = &sync.Mutex{}
		m.installMu[lang] = lock
	}
	return lock
}

func (m *Manager) ensureClient(ctx context.Context, spec *languageSpec, root string) (*Client, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, errorf("invalid_path", "resolve workspace root: %v", err)
	}
	root = absRoot
	key := spec.ID + "|" + root
	m.mu.Lock()
	if existing := m.clients[key]; existing != nil {
		select {
		case <-existing.done:
			delete(m.clients, key)
		default:
			m.mu.Unlock()
			return existing, nil
		}
	}
	if call := m.starting[key]; call != nil {
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-call.done:
			if call.err != nil {
				return nil, call.err
			}
			m.mu.Lock()
			c := m.clients[key]
			m.mu.Unlock()
			if c == nil {
				return nil, errorf("lsp_start_failed", "language server did not start")
			}
			return c, nil
		}
	}
	call := &startCall{done: make(chan struct{}), gen: m.generation}
	m.starting[key] = call
	m.mu.Unlock()

	installLock := m.installLock(spec.ID)
	installLock.Lock()
	serverPath, ensureErr := ensureServer(ctx, spec, m.cacheDir, m.getenv)
	installLock.Unlock()
	if ensureErr != nil {
		return m.completeStart(key, call, nil, ensureErr)
	}
	client, startErr := startClient(ctx, spec, serverPath, root)
	if startErr != nil {
		return m.completeStart(key, call, nil, startErr)
	}
	return m.completeStart(key, call, client, nil)
}

func (m *Manager) completeStart(key string, call *startCall, c *Client, err error) (*Client, error) {
	var stale *Client
	m.mu.Lock()
	delete(m.starting, key)
	if err == nil && c != nil {
		if call.gen != m.generation {
			stale = c
			err = errorf("lsp_shutdown", "manager shut down while starting language server")
			call.err = err
			c = nil
		} else {
			m.clients[key] = c
		}
	} else {
		call.err = err
	}
	safeCloseDone(call)
	m.mu.Unlock()
	if stale != nil {
		_ = stale.Close(context.Background())
	}
	return c, err
}

func ensureWithinRoot(root, file string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return errorf("invalid_path", "resolve workspace root: %v", err)
	}
	realFile, err := filepath.EvalSymlinks(file)
	if err != nil {
		return errorf("not_found", "resolve file %s: %v", file, err)
	}
	rel, err := filepath.Rel(realRoot, realFile)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errorf("path_outside_workspace", "path %s resolves outside workspace root %s", file, root)
	}
	return nil
}

func safeCloseDone(call *startCall) {
	if call != nil && call.done != nil {
		close(call.done)
		call.done = nil
	}
}

// ResolveTarget resolves a directory or file target to a language and root.
type Target struct {
	Root     string
	Language *languageSpec
	File     string
}

func ResolveTarget(path, language string) (Target, error) {
	raw := strings.TrimSpace(path)
	if raw == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return Target{}, errorf("invalid_path", "resolve working directory: %v", err)
		}
		raw = cwd
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return Target{}, errorf("invalid_path", "resolve path: %v", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Target{}, errorf("not_found", "stat %s: %v", abs, err)
	}
	requested := strings.TrimSpace(language)
	if !info.IsDir() {
		spec := (*languageSpec)(nil)
		if requested != "" {
			spec = languageByID(requested)
			if spec == nil {
				return Target{}, errorf("unsupported_language", "language %q is not supported", language)
			}
		} else {
			spec = languageForFile(abs)
			if spec == nil {
				return Target{}, errorf("unsupported_language", "no language server configured for %s", filepath.Base(abs))
			}
		}
		root := resolveFileRoot(abs, spec)
		if err := ensureWithinRoot(root, abs); err != nil {
			return Target{}, err
		}
		return Target{Root: root, Language: spec, File: abs}, nil
	}
	if requested != "" {
		spec := languageByID(requested)
		if spec == nil {
			return Target{}, errorf("unsupported_language", "language %q is not supported", language)
		}
		root, err := resolveDirRoot(abs, spec)
		if err != nil {
			return Target{}, err
		}
		return Target{Root: root, Language: spec}, nil
	}
	detections, err := Detect(abs)
	if err != nil {
		return Target{}, err
	}
	if len(detections) == 0 {
		repoRoot := findRepoRoot(abs)
		if repoRoot != abs {
			detections, err = Detect(repoRoot)
			if err != nil {
				return Target{}, err
			}
		}
	}
	if len(detections) == 0 {
		return Target{}, errorf("unsupported_language", "no supported language markers found under %s; pass a path or language", abs)
	}
	if len(detections) > 1 {
		rootDetections := make([]Detection, 0, len(detections))
		for _, det := range detections {
			if det.Root == abs {
				rootDetections = append(rootDetections, det)
			}
		}
		if len(rootDetections) == 1 {
			detections = rootDetections
		} else {
			choices := make([]string, 0, len(detections))
			for _, det := range detections {
				choices = append(choices, det.Language+"@"+displayPath(abs, det.Root))
			}
			return Target{}, errorf("multiple_workspaces", "multiple language workspaces detected (%s); pass path or language", strings.Join(choices, ", "))
		}
	}
	spec := languageByID(detections[0].Language)
	if spec == nil {
		return Target{}, errorf("unsupported_language", "language %s is not supported", detections[0].Language)
	}
	return Target{Root: detections[0].Root, Language: spec}, nil
}

func resolveDirRoot(dir string, spec *languageSpec) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", errorf("invalid_path", "resolve path: %v", err)
	}
	boundary := findRepoRoot(abs)
	for current := abs; ; current = filepath.Dir(current) {
		if _, ok := findMarker(current, spec.Markers); ok {
			return current, nil
		}
		if current == boundary {
			break
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
	}
	detections, err := Detect(abs)
	if err != nil {
		return "", err
	}
	matches := make([]Detection, 0, len(detections))
	for _, det := range detections {
		if det.Language == spec.ID {
			matches = append(matches, det)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0].Root, nil
	case 0:
		return "", errorf("unsupported_language", "no %s workspace marker found under %s; pass a path containing %s", spec.Name, abs, strings.Join(spec.Markers, "/"))
	default:
		choices := make([]string, 0, len(matches))
		for _, det := range matches {
			choices = append(choices, spec.ID+"@"+displayPath(abs, det.Root))
		}
		return "", errorf("multiple_workspaces", "multiple %s workspaces detected (%s); pass a path inside one workspace", spec.Name, strings.Join(choices, ", "))
	}
}

// Status detects supported language workspaces under root and reports whether
// each server is already installed.
func (m *Manager) Status(root string) ([]Detection, error) {
	detections, err := Detect(root)
	if err != nil {
		return nil, err
	}
	for i := range detections {
		spec := languageByID(detections[i].Language)
		if spec == nil {
			continue
		}
		path, ok := resolveServer(spec, m.cacheDir, m.getenv)
		detections[i].Ready = ok
		detections[i].Server = path
		detections[i].Auto = m.autoInstall
		detections[i].Hint = spec.Hint
		if path != "" {
			detections[i].Command = spec.Command
		}
	}
	sort.Slice(detections, func(i, j int) bool {
		if detections[i].Language != detections[j].Language {
			return detections[i].Language < detections[j].Language
		}
		return detections[i].Root < detections[j].Root
	})
	return detections, nil
}

// Readiness returns a short status map for diagnostics.
func (m *Manager) CacheDirPath() string { return m.cacheDir }

// WaitForServerReady is a helper for tests and CLI warm-up: it ensures the
// server for the target language is installed and starts a client.
func (m *Manager) Warm(ctx context.Context, path, language string) (Detection, error) {
	target, err := ResolveTarget(path, language)
	if err != nil {
		return Detection{}, err
	}
	if _, err := m.ensureClient(ctx, target.Language, target.Root); err != nil {
		return Detection{}, err
	}
	serverPath, _ := resolveServer(target.Language, m.cacheDir, m.getenv)
	return Detection{
		Language: target.Language.ID,
		Name:     target.Language.Name,
		Root:     target.Root,
		Server:   serverPath,
		Command:  target.Language.Command,
		Ready:    true,
		Auto:     m.autoInstall,
	}, nil
}
