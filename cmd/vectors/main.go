// Command vectors generates or verifies the golden format vectors under
// spec/vectors. It doubles as a replay tool: -verify decodes the committed
// binary fixtures with internal/segment and internal/proto and compares the
// results with the expected JSON, so a sibling-language implementation can be
// checked against the same fixtures.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/proto"
	"github.com/elcoosp/solera/internal/segment"
)

type segRecord struct {
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	Flags  uint32 `json:"flags"`
	Trace  string `json:"trace"`
	Key    string `json:"key"`
	Data   string `json:"data"`
}

type protoFrame struct {
	Op   uint8  `json:"op"`
	Seq  uint32 `json:"seq"`
	Key  string `json:"key"`
	Data string `json:"data"`
}

func main() {
	dir := flag.String("dir", "spec/vectors", "vector directory")
	verify := flag.Bool("verify", false, "verify committed vectors instead of writing them")
	flag.Parse()

	if *verify {
		if err := runVerify(*dir); err != nil {
			fmt.Fprintln(os.Stderr, "vectors:", err)
			os.Exit(1)
		}
		fmt.Println("vectors verified")
		return
	}
	if err := runGenerate(*dir); err != nil {
		fmt.Fprintln(os.Stderr, "vectors:", err)
		os.Exit(1)
	}
	fmt.Println("vectors written to", *dir)
}

func buildSegment() ([]byte, []segRecord, error) {
	mem := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(mem, 1<<20)
	if err != nil {
		return nil, nil, fmt.Errorf("open segment: %w", err)
	}
	keyA := [32]byte{0xaa}
	keyB := [32]byte{0xbb}
	var traceA [segment.TraceIDSize]byte
	for i := range traceA {
		traceA[i] = byte(0xa0 + i)
	}
	if _, err := seg.AppendRecordTraced(keyA, []byte("hello"), segment.FlagData, traceA); err != nil {
		return nil, nil, fmt.Errorf("append A: %w", err)
	}
	dataB := bytes.Repeat([]byte{0x42}, 100)
	if _, err := seg.Append(keyB, dataB); err != nil {
		return nil, nil, fmt.Errorf("append B: %w", err)
	}
	if _, err := seg.AppendTombstone(keyA); err != nil {
		return nil, nil, fmt.Errorf("tombstone A: %w", err)
	}
	raw := make([]byte, seg.Size())
	if _, err := mem.ReadAt(raw, 0); err != nil {
		return nil, nil, fmt.Errorf("read raw: %w", err)
	}
	var recs []segRecord
	for _, r := range seg.Replay() {
		recs = append(recs, segRecord{
			Offset: r.Offset,
			Size:   r.Size,
			Flags:  uint32(r.Flags),
			Trace:  hex.EncodeToString(r.TraceID[:]),
			Key:    hex.EncodeToString(r.Key[:]),
			Data:   hex.EncodeToString(r.Data),
		})
	}
	return raw, recs, nil
}

func buildProto() ([]byte, []protoFrame, error) {
	key := [32]byte{0x01, 0x02}
	handle := proto.Handle{Offset: 4096, Length: 64, Generation: 3}
	frames := []proto.Frame{
		{Op: proto.OpPut, Seq: 1, Key: key, Data: []byte("payload")},
		{Op: proto.OpGet, Seq: 2, Key: key},
		{Op: proto.OpDel, Seq: 3, Key: key},
		{Op: proto.OpRel, Seq: 4, Data: proto.EncodeHandle(handle)},
		{Op: proto.OpOK, Seq: 5},
		{Op: proto.OpErr, Seq: 6},
		{Op: proto.OpData, Seq: 7, Key: key, Data: []byte{1, 2, 3, 4}},
		{Op: proto.OpNotFound, Seq: 8},
	}
	var buf bytes.Buffer
	var out []protoFrame
	for _, f := range frames {
		if err := f.Encode(&buf); err != nil {
			return nil, nil, fmt.Errorf("encode frame seq %d: %w", f.Seq, err)
		}
		out = append(out, protoFrame{
			Op:   uint8(f.Op),
			Seq:  f.Seq,
			Key:  hex.EncodeToString(f.Key[:]),
			Data: hex.EncodeToString(f.Data),
		})
	}
	return buf.Bytes(), out, nil
}

func runGenerate(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	segRaw, recs, err := buildSegment()
	if err != nil {
		return err
	}
	protoRaw, frames, err := buildProto()
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "segment-basic.bin"), segRaw, 0o644); err != nil {
		return fmt.Errorf("write segment bin: %w", err)
	}
	if err := writeJSON(filepath.Join(dir, "segment-basic.json"), recs); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "proto-frames.bin"), protoRaw, 0o644); err != nil {
		return fmt.Errorf("write proto bin: %w", err)
	}
	if err := writeJSON(filepath.Join(dir, "proto-frames.json"), frames); err != nil {
		return err
	}
	manifest := fmt.Sprintf("%s  segment-basic.bin\n%s  proto-frames.bin\n",
		sha256Hex(segRaw), sha256Hex(protoRaw))
	if err := os.WriteFile(filepath.Join(dir, "MANIFEST.sha256"), []byte(manifest), 0o644); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	return nil
}

func runVerify(dir string) error {
	segRaw, wantRecs, err := buildSegment()
	if err != nil {
		return err
	}
	protoRaw, wantFrames, err := buildProto()
	if err != nil {
		return err
	}
	gotSeg, err := os.ReadFile(filepath.Join(dir, "segment-basic.bin"))
	if err != nil {
		return fmt.Errorf("read segment vector: %w", err)
	}
	if !bytes.Equal(gotSeg, segRaw) {
		return errors.New("segment-basic.bin differs from generator output")
	}
	gotProto, err := os.ReadFile(filepath.Join(dir, "proto-frames.bin"))
	if err != nil {
		return fmt.Errorf("read proto vector: %w", err)
	}
	if !bytes.Equal(gotProto, protoRaw) {
		return errors.New("proto-frames.bin differs from generator output")
	}
	manifest, err := os.ReadFile(filepath.Join(dir, "MANIFEST.sha256"))
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	want := fmt.Sprintf("%s  segment-basic.bin\n%s  proto-frames.bin\n", sha256Hex(gotSeg), sha256Hex(gotProto))
	if string(manifest) != want {
		return errors.New("MANIFEST.sha256 mismatch")
	}

	// Replay tool: decode the committed binaries through the real readers.
	var gotRecs []segRecord
	mem := device.NewMemDevice(len(gotSeg))
	if _, err := mem.WriteAt(gotSeg, 0); err != nil {
		return fmt.Errorf("load segment vector: %w", err)
	}
	seg, err := segment.Open(mem, int64(len(gotSeg))+64)
	if err != nil {
		return fmt.Errorf("open vector segment: %w", err)
	}
	for _, r := range seg.Replay() {
		gotRecs = append(gotRecs, segRecord{
			Offset: r.Offset, Size: r.Size, Flags: uint32(r.Flags),
			Trace: hex.EncodeToString(r.TraceID[:]),
			Key:   hex.EncodeToString(r.Key[:]), Data: hex.EncodeToString(r.Data),
		})
	}
	if err := compareJSON(filepath.Join(dir, "segment-basic.json"), gotRecs, wantRecs); err != nil {
		return err
	}

	var gotFrames []protoFrame
	rd := bytes.NewReader(gotProto)
	for i := 0; i < len(wantFrames); i++ {
		f, err := proto.Decode(rd)
		if err != nil {
			return fmt.Errorf("decode frame %d: %w", i, err)
		}
		gotFrames = append(gotFrames, protoFrame{
			Op: uint8(f.Op), Seq: f.Seq,
			Key: hex.EncodeToString(f.Key[:]), Data: hex.EncodeToString(f.Data),
		})
	}
	return compareJSON(filepath.Join(dir, "proto-frames.json"), gotFrames, wantFrames)
}

func compareJSON(path string, got, want any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	t := reflect.TypeOf(want)
	ptr := reflect.New(t)
	if err := json.Unmarshal(raw, ptr.Interface()); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	if !reflect.DeepEqual(ptr.Elem().Interface(), want) {
		return fmt.Errorf("%s does not match expected records", path)
	}
	if !reflect.DeepEqual(got, want) {
		return fmt.Errorf("%s does not match decoded output", path)
	}
	return nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal %s: %w", path, err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
