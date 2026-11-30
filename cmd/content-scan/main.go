// Command content-scan runs the upload content inspector over an existing blob
// directory so an operator can see what a policy would block before enabling it.
//
// Usage:
//
//	content-scan [-json] [-min-bytes N] <blob dir>
//
// It reads only the leading bytes of each blob and prints a summary plus one
// line per hit. It never modifies or deletes anything.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	filesapp "telesrv/internal/app/files"
)

// scanPrefixBytes mirrors the inspector's sample cap without exporting it; the
// inspector re-samples internally, this only bounds the read.
const scanPrefixBytes = 64 << 10

type hit struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Verdict string `json:"verdict"`
	Kind    string `json:"kind"`
	Reason  string `json:"reason"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "content-scan:", err)
		os.Exit(1)
	}
}

func run() error {
	jsonOut := flag.Bool("json", false, "emit the hit list as JSON")
	minBytes := flag.Int64("min-bytes", 0, "skip blobs smaller than this many bytes")
	flag.Parse()

	root := flag.Arg(0)
	if root == "" {
		root = "data/blobs"
	}
	info, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", root)
	}

	counts := map[string]int{}
	var hits []hit
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.Size() < *minBytes {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		prefix, readErr := io.ReadAll(io.LimitReader(f, scanPrefixBytes))
		closeErr := f.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		result := filesapp.InspectBlobPrefix(prefix, fi.Size() > int64(len(prefix)), "", filepath.Base(path))
		verdict := result.Verdict.String()
		counts[verdict]++
		if result.Verdict != filesapp.ContentOK {
			hits = append(hits, hit{
				Path:    filepath.ToSlash(path),
				Size:    fi.Size(),
				Verdict: verdict,
				Kind:    result.Kind,
				Reason:  result.Reason,
			})
		}
		return nil
	})
	if err != nil {
		return err
	}

	sort.Slice(hits, func(i, j int) bool { return hits[i].Path < hits[j].Path })

	total := 0
	for _, n := range counts {
		total += n
	}

	if *jsonOut {
		out := struct {
			Root   string         `json:"root"`
			Total  int            `json:"total"`
			Counts map[string]int `json:"counts"`
			Hits   []hit          `json:"hits"`
		}{Root: filepath.ToSlash(root), Total: total, Counts: counts, Hits: hits}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return errors.Join(enc.Encode(out))
	}

	fmt.Printf("scanned %d blobs under %s\n", total, root)
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("  %-20s %d\n", k, counts[k])
	}
	for _, h := range hits {
		fmt.Printf("  %-20s %s (%s, %s)\n", h.Verdict, h.Path, h.Kind, h.Reason)
	}
	return nil
}
