package nup

import (
	"fmt"
	"sort"
	"strings"
)

// DedupeBases removes redundant base packages: when a package set holds more
// than one base package (KaiDump 1.0.x wrote its "Game" and "Base" selections
// as two bases with the same files, the "Game" one only carrying the update's
// version number), it keeps the lowest-version base, with its own metadata,
// and every non-base package, in their original order.
//
// It refuses unless every base has the same title ID and exactly the same
// files (path, size and SHA-256), so no content can be lost; a set with at
// most one base is returned unchanged.
func DedupeBases(packages []Package) ([]Package, error) {
	var bases []int
	for i, p := range packages {
		if p.Kind == 0 {
			bases = append(bases, i)
		}
	}
	if len(bases) <= 1 {
		return packages, nil
	}
	keep := bases[0]
	for _, i := range bases[1:] {
		if packages[i].Version < packages[keep].Version {
			keep = i
		}
	}
	k := &packages[keep]
	for _, i := range bases {
		if i == keep {
			continue
		}
		p := &packages[i]
		if p.TitleID != k.TitleID {
			return nil, fmt.Errorf("refusing to dedupe base packages: title IDs differ (%016X v%d vs %016X v%d)", p.TitleID, p.Version, k.TitleID, k.Version)
		}
		if diff := filesDiffer(k, p); diff != "" {
			return nil, fmt.Errorf("refusing to dedupe base packages %016X v%d and v%d: %s", k.TitleID, k.Version, p.Version, diff)
		}
	}
	out := make([]Package, 0, len(packages)-len(bases)+1)
	for i, p := range packages {
		if p.Kind != 0 || i == keep {
			out = append(out, p)
		}
	}
	return out, nil
}

// filesDiffer describes the first difference between two packages' file
// sets (path, size, SHA-256) and directory lists, or returns "".
func filesDiffer(a, b *Package) string {
	if len(a.Files) != len(b.Files) {
		return fmt.Sprintf("%d vs %d files", len(a.Files), len(b.Files))
	}
	paths := make([]string, 0, len(a.Files))
	for path := range a.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		sa, sb := a.Files[path], b.Files[path]
		if sb == nil {
			return fmt.Sprintf("%s is missing from one", path)
		}
		if sa.Size() != sb.Size() {
			return fmt.Sprintf("%s differs in size", path)
		}
		da, oka := sa.recordedDigest()
		db, okb := sb.recordedDigest()
		if !oka || !okb {
			return fmt.Sprintf("%s has no recorded SHA-256", path)
		}
		if da != db {
			return fmt.Sprintf("%s differs in SHA-256", path)
		}
	}
	if strings.Join(sortedCopy(a.Directories), "\x00") != strings.Join(sortedCopy(b.Directories), "\x00") {
		return "directory lists differ"
	}
	return ""
}

func sortedCopy(s []string) []string {
	c := append([]string(nil), s...)
	sort.Strings(c)
	return c
}

// recordedDigest is the SHA-256 the archive's table records for a file read
// from an archive.
func (s *Source) recordedDigest() ([32]byte, bool) {
	if s == nil || s.archive == nil {
		return [32]byte{}, false
	}
	return s.archive.files[s.index].digest, true
}
