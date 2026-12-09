package drill

import (
	"fmt"
	"path/filepath"
	"strings"
)

// InitialFile prefers the required .hpp matching the entry file, then the first
// required .hpp, and otherwise the entry file.
func (d Drill) InitialFile() string {
	matchingHeader := strings.TrimSuffix(filepath.Base(d.EntryFile), filepath.Ext(d.EntryFile)) + ".hpp"
	firstHeader := ""
	for _, file := range d.StudentFiles {
		if filepath.Ext(file) != ".hpp" {
			continue
		}
		if filepath.Base(file) == matchingHeader {
			return file
		}
		if firstHeader == "" {
			firstHeader = file
		}
	}
	if firstHeader != "" {
		return firstHeader
	}
	return d.EntryFile
}

// StudentPaths includes the entry even for manifests written before ownership
// metadata existed. Unlisted attachments remain exercise-provided resources.
func (d Drill) StudentPaths() (required, optional []string, err error) {
	seen := make(map[string]bool)
	add := func(path string, isOptional bool) error {
		if !filepath.IsLocal(path) || filepath.Clean(path) == "." {
			return fmt.Errorf("invalid student filename: %q", path)
		}
		path = filepath.Clean(path)
		if oldOptional, exists := seen[path]; exists {
			if oldOptional != isOptional {
				return fmt.Errorf("student file %q is both required and optional", path)
			}
			return nil
		}
		for other := range seen {
			if strings.HasPrefix(path, other+string(filepath.Separator)) || strings.HasPrefix(other, path+string(filepath.Separator)) {
				return fmt.Errorf("student file paths overlap: %q and %q", other, path)
			}
		}
		seen[path] = isOptional
		if isOptional {
			optional = append(optional, path)
		} else {
			required = append(required, path)
		}
		return nil
	}
	if err := add(d.EntryFile, false); err != nil {
		return nil, nil, err
	}
	for _, group := range []struct {
		paths    []string
		optional bool
	}{{d.StudentFiles, false}, {d.OptionalStudentFiles, true}} {
		for _, path := range group.paths {
			if err := add(path, group.optional); err != nil {
				return nil, nil, err
			}
		}
	}
	return required, optional, nil
}

// StarterContent returns the initial baseline content for a required student
// file, if the drill defines one.
func (d Drill) StarterContent(path string) (string, bool) {
	if len(d.StarterFiles) == 0 {
		return "", false
	}
	target := filepath.Clean(path)
	for name, content := range d.StarterFiles {
		if filepath.Clean(name) == target {
			return content, true
		}
	}
	return "", false
}

// StarterFileMap validates and normalizes starter file paths. Every starter
// file must be a local path matching a required student file.
func (d Drill) StarterFileMap() (map[string]string, error) {
	if len(d.StarterFiles) == 0 {
		return nil, nil
	}
	required, _, err := d.StudentPaths()
	if err != nil {
		return nil, err
	}
	isRequired := make(map[string]bool, len(required))
	for _, path := range required {
		isRequired[path] = true
	}
	out := make(map[string]string, len(d.StarterFiles))
	for name, content := range d.StarterFiles {
		if !filepath.IsLocal(name) || filepath.Clean(name) == "." {
			return nil, fmt.Errorf("invalid starter filename: %q", name)
		}
		clean := filepath.Clean(name)
		if !isRequired[clean] {
			return nil, fmt.Errorf("starter file %q is not a required student file", name)
		}
		if _, exists := out[clean]; exists {
			return nil, fmt.Errorf("duplicate starter file: %q", clean)
		}
		out[clean] = content
	}
	return out, nil
}
