package filecube

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SourceGeneration identifies one version of a source file. Every derived
// artifact (Parquet copy, metadata, rankings, level counts, in-memory query
// caches) is bound to a generation, so replacing the file behind a saved
// connection can never serve the previous file's members.
//
// The identity is the normalized path, byte size, precise modification time,
// and a hash of the first and last 64 KiB. The sample catches an external
// tool that rewrites a file while preserving both size and mtime when the
// change touches the head or tail (headers, appended or reordered rows near
// either end); a same-size, same-mtime edit confined to the middle of a large
// file is the documented residual case.
type SourceGeneration struct {
	Path    string
	Size    int64
	ModTime time.Time
	Sample  string
	id      string
}

const generationSampleBytes = 64 << 10

// ErrSourceChanged reports that the source was modified while a derived
// artifact was being built; the artifact was discarded, not published.
var ErrSourceChanged = errors.New("source file changed while it was being prepared")

// CurrentSourceGeneration reads the generation of the file at path now.
func CurrentSourceGeneration(path string) (SourceGeneration, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	abs = filepath.Clean(abs)
	info, err := os.Stat(abs)
	if err != nil {
		return SourceGeneration{}, err
	}
	if info.IsDir() {
		return SourceGeneration{}, fmt.Errorf("source path is a directory: %s", abs)
	}
	sample, err := sampleHash(abs, info.Size())
	if err != nil {
		return SourceGeneration{}, err
	}
	gen := SourceGeneration{Path: abs, Size: info.Size(), ModTime: info.ModTime().UTC(), Sample: sample}
	gen.id = gen.computeID()
	return gen, nil
}

// ID is a short stable token for file names and cache keys.
func (g SourceGeneration) ID() string {
	if g.id != "" {
		return g.id
	}
	return g.computeID()
}

func (g SourceGeneration) computeID() string {
	sum := sha1.Sum([]byte(strings.ToLower(g.Path) + "|" + fmt.Sprint(g.Size) + "|" + fmt.Sprint(g.ModTime.UnixNano()) + "|" + g.Sample))
	return hex.EncodeToString(sum[:8])
}

// Matches reports whether the file still has this generation.
func (g SourceGeneration) Matches() bool {
	current, err := CurrentSourceGeneration(g.Path)
	return err == nil && current.ID() == g.ID()
}

func sampleHash(path string, size int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha1.New()
	head := int64(generationSampleBytes)
	if size < head {
		head = size
	}
	if _, err := io.CopyN(h, f, head); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if size > 2*generationSampleBytes {
		if _, err := f.Seek(size-generationSampleBytes, io.SeekStart); err != nil {
			return "", err
		}
		if _, err := io.CopyN(h, f, generationSampleBytes); err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
	} else if size > head {
		if _, err := io.Copy(h, f); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8]), nil
}

// generationParquetPath names the Parquet copy for one source generation.
// Distinct names make reuse a pure name lookup: no mtime tolerance, and LRU
// access-time touches cannot make an old copy look fresh.
func generationParquetPath(cacheDir string, gen SourceGeneration) string {
	return filepath.Join(cacheDir, sourceHash(gen.Path)+"."+gen.ID()+".parquet")
}

// removeObsoleteGenerations deletes Parquet copies of other generations of
// the same source, plus the pre-generation `<hash>.parquet` layout. Files an
// older open entry still reads are locked on Windows; those deletes fail and
// are retried on a later open or by cache pruning.
func removeObsoleteGenerations(cacheDir string, gen SourceGeneration) {
	retireParquetGenerations(cacheDir, gen, generationParquetPath(cacheDir, gen))
}

func retireParquetGenerations(dir string, gen SourceGeneration, keep ...string) {
	protected := map[string]bool{}
	for _, name := range keep {
		protected[name] = true
	}
	matches, _ := filepath.Glob(filepath.Join(dir, sourceHash(gen.Path)+".*parquet"))
	var obsolete []string
	for _, name := range matches {
		if !protected[name] {
			obsolete = append(obsolete, name)
		}
	}
	if len(obsolete) > 0 {
		time.AfterFunc(retiredEntryCloseDelay, func() {
			if gen.Matches() {
				for _, name := range obsolete {
					_ = os.Remove(name)
				}
			}
		})
	}
}
