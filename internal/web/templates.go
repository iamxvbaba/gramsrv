package web

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.uber.org/zap"
)

// The public pages are real .tmpl files embedded in the binary. Mirroring
// Forgejo's convention, an operator can drop a same-named file under
// <CustomTemplatesDir>/templates/ to replace one wholesale. Overrides are
// unsupported and may break across upgrades; a template that fails to parse or
// execute falls back to the embedded default rather than taking the page down.
//
//go:embed templates/*.tmpl
var templateFS embed.FS

const embeddedTemplateDir = "templates"

// templateSet holds the embedded defaults and the active (possibly overridden)
// templates for one handler. It is built once per handler so a custom directory
// is parsed at construction, not per request.
type templateSet struct {
	logger *zap.Logger
	defs   map[string]*template.Template
	active map[string]*template.Template
}

func loadTemplateSet(customDir string, logger *zap.Logger) (*templateSet, error) {
	if logger == nil {
		logger = zap.NewNop()
	}
	set := &templateSet{
		logger: logger,
		defs:   make(map[string]*template.Template),
		active: make(map[string]*template.Template),
	}
	entries, err := fs.ReadDir(templateFS, embeddedTemplateDir)
	if err != nil {
		return nil, fmt.Errorf("read embedded templates: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".tmpl") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".tmpl")
		raw, err := templateFS.ReadFile(embeddedTemplateDir + "/" + entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read embedded template %s: %w", name, err)
		}
		def, err := template.New(name).Parse(string(raw))
		if err != nil {
			return nil, fmt.Errorf("parse embedded template %s: %w", name, err)
		}
		set.defs[name] = def
		set.active[name] = def
	}
	if dir := strings.TrimSpace(customDir); dir != "" {
		set.loadOverrides(filepath.Join(dir, "templates"))
	}
	return set, nil
}

// loadOverrides parses each same-named .tmpl under dir and substitutes it for
// the embedded default. A missing file is normal; an unreadable or unparsable
// one is a warning and leaves the default in place.
func (s *templateSet) loadOverrides(dir string) {
	for name := range s.defs {
		path := filepath.Join(dir, name+".tmpl")
		raw, err := os.ReadFile(path)
		if err != nil {
			if !os.IsNotExist(err) {
				s.logger.Warn("custom web template is unreadable; using embedded default",
					zap.String("path", path), zap.Error(err))
			}
			continue
		}
		custom, err := template.New(name).Parse(string(raw))
		if err != nil {
			s.logger.Warn("custom web template failed to parse; using embedded default",
				zap.String("path", path), zap.Error(err))
			continue
		}
		s.active[name] = custom
		s.logger.Info("custom public web template loaded", zap.String("template", name), zap.String("path", path))
	}
}

// execute renders name into w, falling back to the embedded default if a custom
// override fails at render time. Rendering happens through a buffer so a failed
// execute cannot emit a partial page.
func (s *templateSet) execute(w io.Writer, name string, data any) error {
	active := s.active[name]
	if active == nil {
		active = s.defs[name]
	}
	if active == nil {
		return fmt.Errorf("unknown template %q", name)
	}
	var buf bytes.Buffer
	if err := active.Execute(&buf, data); err != nil {
		def := s.defs[name]
		if def == nil || active == def {
			return err
		}
		s.logger.Warn("custom web template failed to execute; using embedded default",
			zap.String("template", name), zap.Error(err))
		buf.Reset()
		if fallbackErr := def.Execute(&buf, data); fallbackErr != nil {
			return fallbackErr
		}
	}
	_, err := w.Write(buf.Bytes())
	return err
}

// EmbeddedTemplateNames lists the embedded default template names, without the
// .tmpl extension, sorted.
func EmbeddedTemplateNames() ([]string, error) {
	entries, err := fs.ReadDir(templateFS, embeddedTemplateDir)
	if err != nil {
		return nil, fmt.Errorf("read embedded templates: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".tmpl") {
			continue
		}
		names = append(names, strings.TrimSuffix(entry.Name(), ".tmpl"))
	}
	sort.Strings(names)
	return names, nil
}

// WriteEmbeddedTemplates dumps the embedded default templates into dir as
// <name>.tmpl files, creating the directory. It backs `telesrv embedded extract`
// so an operator can start from the shipped pages.
func WriteEmbeddedTemplates(dir string) error {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	entries, err := fs.ReadDir(templateFS, embeddedTemplateDir)
	if err != nil {
		return fmt.Errorf("read embedded templates: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create template directory: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".tmpl") {
			continue
		}
		raw, err := templateFS.ReadFile(embeddedTemplateDir + "/" + entry.Name())
		if err != nil {
			return fmt.Errorf("read embedded template %s: %w", entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(dir, entry.Name()), raw, 0o644); err != nil {
			return fmt.Errorf("write template %s: %w", entry.Name(), err)
		}
	}
	return nil
}
