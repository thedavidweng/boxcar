package nup

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeDoubleBase writes what KaiDump 1.0.x produced when both "Game" and
// "Base" were selected: a base package carrying the update's version
// (v131072, "Game") followed by the real base (v0), plus a DLC. NUP v1 forbids
// two bases, so Pack cannot write it: the "Game" package is packed as an
// update and its record is patched to a base (kind byte, identity UUID and
// table SHA-256 recomputed). gameFiles overrides the "Game" package's files
// (nil: identical to the base).
func writeDoubleBase(t *testing.T, path string, gameFiles map[string][]byte) {
	t.Helper()
	baseFiles := map[string][]byte{
		"exefs/main":      []byte(strings.Repeat("main-code ", 300)),
		"romfs/data.bin":  []byte(strings.Repeat("level data ", 2000)),
		"romfs/empty.txt": {},
		"romfs/sub/a.txt": []byte("hello"),
	}
	if gameFiles == nil {
		gameFiles = baseFiles
	}
	srcs := func(m map[string][]byte) map[string]*Source {
		out := map[string]*Source{}
		for k, v := range m {
			out[k] = SourceData(v)
		}
		return out
	}
	pkgs := []Package{
		{TitleID: testTID, Version: 131072, Kind: 1, Metadata: []TLV{{Kind: 5, Data: []byte("game-meta-v131072")}}, Files: srcs(gameFiles)},
		{TitleID: testTID, Version: 0, Kind: 0, Metadata: []TLV{{Kind: 5, Data: []byte("base-meta-v0")}}, Files: srcs(baseFiles)},
		{TitleID: testTID + 0x1001, Version: 65536, Kind: 2, Metadata: []TLV{{Kind: 5, Data: []byte("dlc")}}, Files: map[string]*Source{"romfs/dlc.bin": SourceData([]byte(strings.Repeat("dlc ", 500)))}},
	}
	if _, err := Pack(context.Background(), pkgs, path, PackOptions{Level: 3, LargeRaw: true}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	to, ts, pc := le.Uint64(data[8:]), le.Uint64(data[16:]), int(le.Uint32(data[72:]))
	toc := data[to : to+ts]
	var ident []byte
	patched := false
	for i := 0; i < pc; i++ {
		rec := toc[48+i*64:]
		if rec[24] == 1 {
			rec[24], rec[25] = 0, 0
			patched = true
		}
		ident = le.AppendUint64(ident, le.Uint64(rec))
		ident = le.AppendUint32(ident, le.Uint32(rec[20:]))
		ident = append(ident, rec[24])
	}
	if !patched {
		t.Fatal("no update record to patch")
	}
	id := sha256.Sum256(ident)
	copy(data[80:96], id[:16])
	th := sha256.Sum256(toc)
	copy(data[24:56], th[:])
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDoubleBaseRefusedByDefault(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "double.nup")
	writeDoubleBase(t, in, nil)
	if _, err := Open(context.Background(), in); err == nil || !strings.Contains(err.Error(), "only one base") {
		t.Fatalf("Open: err = %v, want one-base refusal", err)
	}
	opts := defaultOptions()
	opts.Output = filepath.Join(dir, "out.nup")
	if _, err := Optimize(context.Background(), in, opts); err == nil || !strings.Contains(err.Error(), "only one base") {
		t.Fatalf("Optimize without DedupeBase: err = %v", err)
	}
	if pathExists(opts.Output) {
		t.Fatal("refused archive produced an output")
	}
}

func TestOptimizeDedupeBase(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "double.nup")
	writeDoubleBase(t, in, nil)
	before := fileSHA(t, in)
	src, err := openPartsFor(context.Background(), in, []string{in}, true)
	if err != nil {
		t.Fatal(err)
	}
	srcPkgs := src.Packages()
	srcContents := src.Contents()
	defer src.Close()

	out := filepath.Join(dir, "out.nup")
	opts := defaultOptions()
	opts.Output = out
	opts.DedupeBase = true
	res := optimizeT(t, in, opts)
	if res.Status != "optimized" || !res.Verified || !res.ContentChanged {
		t.Fatalf("result = %+v", res)
	}
	if fileSHA(t, in) != before {
		t.Fatal("input modified")
	}
	if res.SizeAfter >= res.SizeBefore {
		t.Errorf("size %d -> %d, want smaller", res.SizeBefore, res.SizeAfter)
	}

	b := openT(t, out) // strict open: exactly one base now
	defer b.Close()
	got := b.Packages()
	if len(got) != 2 || got[0].Kind != 0 || got[0].Version != 0 || got[1].Kind != 2 {
		t.Fatalf("packages = %+v", got)
	}
	if string(got[0].Metadata[0].Data) != "base-meta-v0" {
		t.Errorf("kept base metadata %q, want the v0 base's", got[0].Metadata[0].Data)
	}
	// Output contents = source's v0 base + DLC, unchanged.
	var want []Content
	for _, c := range srcContents {
		if !(c.Kind == 0 && c.Version != 0) {
			want = append(want, c)
		}
	}
	if err := CompareContents(want, b.Contents()); err != nil {
		t.Fatalf("contents: %v", err)
	}
	if _, err := b.Verify(context.Background(), nil); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if len(srcPkgs) != 3 {
		t.Fatalf("source packages = %d", len(srcPkgs))
	}
}

func TestOptimizeDedupeBaseRefusesDifferentBases(t *testing.T) {
	for name, game := range map[string]map[string][]byte{
		"content": {"exefs/main": []byte(strings.Repeat("main-CODE ", 300)), "romfs/data.bin": []byte(strings.Repeat("level data ", 2000)), "romfs/empty.txt": {}, "romfs/sub/a.txt": []byte("hello")},
		"missing": {"exefs/main": []byte(strings.Repeat("main-code ", 300)), "romfs/data.bin": []byte(strings.Repeat("level data ", 2000)), "romfs/empty.txt": {}},
		"size":    {"exefs/main": []byte(strings.Repeat("main-code ", 300)), "romfs/data.bin": []byte(strings.Repeat("level data ", 2000)), "romfs/empty.txt": {}, "romfs/sub/a.txt": []byte("hello!")},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			in := filepath.Join(dir, "double.nup")
			writeDoubleBase(t, in, game)
			opts := defaultOptions()
			opts.Output = filepath.Join(dir, "out.nup")
			opts.DedupeBase = true
			_, err := Optimize(context.Background(), in, opts)
			if err == nil || !strings.Contains(err.Error(), "refusing to dedupe") {
				t.Fatalf("err = %v, want refusal", err)
			}
			if pathExists(opts.Output) {
				t.Fatal("refused archive produced an output")
			}
		})
	}
}

// TestDedupeBaseSingleBaseUnchanged: the option is a no-op for compliant
// archives.
func TestDedupeBaseSingleBaseUnchanged(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "kaidump.nup")
	writeKaiDump(t, in)
	a := filepath.Join(dir, "a.nup")
	b := filepath.Join(dir, "b.nup")
	opts := defaultOptions()
	opts.Force = true
	opts.Output = a
	optimizeT(t, in, opts)
	opts.Output = b
	opts.DedupeBase = true
	res := optimizeT(t, in, opts)
	if res.ContentChanged {
		t.Error("single-base archive reported a content change")
	}
	if fileSHA(t, a) != fileSHA(t, b) {
		t.Error("DedupeBase changed a single-base archive")
	}
}
