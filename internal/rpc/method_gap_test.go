package rpc

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestUnregisteredCanonicalMethodsMatchInventory pins the list of canonical
// semantic methods that have no handler in internal/rpc against the inventory
// allowlist in docs/unimplemented-areas.md (section 1.1). Adding a new
// unregistered method without documenting it fails this test; implementing a
// documented gap only shrinks the computed list and is allowed.
func TestUnregisteredCanonicalMethodsMatchInventory(t *testing.T) {
	tdDirOutput, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/iamxvbaba/td").Output()
	if err != nil {
		t.Skipf("cannot locate td module: %v", err)
	}
	tdDir := strings.TrimSpace(string(tdDirOutput))
	metadataPath := filepath.Join(tdDir, "tlprofile", "tl_profile_metadata_gen.go")
	metadata, err := os.ReadFile(metadataPath)
	if err != nil {
		t.Fatalf("read tlprofile metadata: %v", err)
	}

	constantToName := make(map[string]string)
	casePattern := regexp.MustCompile(`case (SemanticMethod\w+):\s*\n\s*return "function", "([^"]+)", true`)
	for _, match := range casePattern.FindAllStringSubmatch(string(metadata), -1) {
		constantToName[match[1]] = match[2]
	}
	if len(constantToName) == 0 {
		t.Fatal("no canonical function metadata parsed from td tlprofile")
	}

	referenced := make(map[string]bool)
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read rpc package dir: %v", err)
	}
	constantRef := regexp.MustCompile(`\b(SemanticMethod\w+)\b`)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for _, match := range constantRef.FindAllStringSubmatch(string(source), -1) {
			referenced[match[1]] = true
		}
	}

	var computedMissing []string
	for constant, qname := range constantToName {
		if !referenced[constant] {
			computedMissing = append(computedMissing, qname)
		}
	}
	sort.Strings(computedMissing)

	docPath := filepath.Join("..", "..", "docs", "unimplemented-areas.md")
	doc, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read inventory doc: %v", err)
	}
	text := string(doc)
	start := strings.Index(text, "### 1.1")
	end := strings.Index(text, "### 1.2")
	if start < 0 || end <= start {
		t.Fatalf("inventory doc missing section 1.1/1.2 markers")
	}
	section := text[start:end]
	allowlisted := make(map[string]bool)
	backtickName := regexp.MustCompile("`((?:[a-z][A-Za-z0-9]*\\.[A-Za-z0-9]+|invokeWith[A-Za-z0-9]+))`")
	for _, match := range backtickName.FindAllStringSubmatch(section, -1) {
		allowlisted[match[1]] = true
	}
	if len(allowlisted) == 0 {
		t.Fatal("inventory doc section 1.1 contains no allowlisted methods")
	}

	nameToConstant := make(map[string]string, len(constantToName))
	for constant, qname := range constantToName {
		nameToConstant[qname] = constant
	}
	for name := range allowlisted {
		if _, ok := nameToConstant[name]; !ok {
			t.Errorf("inventory allowlist contains non-canonical method %q", name)
		}
	}

	var undocumented []string
	for _, name := range computedMissing {
		if !allowlisted[name] {
			undocumented = append(undocumented, name)
		}
	}
	if len(undocumented) > 0 {
		t.Fatalf("canonical methods with no handler and no inventory allowlist entry (update docs/unimplemented-areas.md section 1.1):\n%s",
			strings.Join(undocumented, "\n"))
	}
}
