package parts

import (
	"bytes"
	"compress/flate"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"

	"github.com/provasign/grove/pkg/backend"
)

const (
	maxObject   = 64 << 20
	maxManifest = 16 << 20
	maxEntries  = 100000
	maxBundle   = 4 << 30
)

// Gob is confined to the trusted builder. Public packs have an explicit
// type, a single bounded DEFLATE stream and one canonical JSON value.
// Use UTF-8 directly for source and compiler rows to avoid base64 expansion.
type publicText struct{ Path, Data string }
type publicJava struct {
	Task, Input, Surface string
	Slots                []string
	Facts                string
}

func packKind(out any) string {
	switch out.(type) {
	case *[]record:
		return "facts"
	case *[]backend.Edge:
		return "links"
	case *[]textFile:
		return "text"
	case *javaOutput:
		return "java"
	case *[]Definition:
		return "locals"
	}
	return ""
}

func (s *Store) publicObject(id, kind string) ([]byte, error) {
	var out any
	switch kind {
	case "grams", "routing", "native":
		return s.read(id)
	case "facts":
		out = new([]record)
	case "links":
		out = new([]backend.Edge)
	case "text":
		out = new([]textFile)
	case "java":
		out = new(javaOutput)
	case "locals":
		out = new([]Definition)
	default:
		return nil, errors.New("unknown object kind")
	}
	if err := s.unpack(id, out); err != nil {
		return nil, err
	}
	switch v := out.(type) {
	case *[]textFile:
		files := make([]publicText, len(*v))
		for i, f := range *v {
			files[i] = publicText{f.Path, string(f.Data)}
		}
		out = &files
	case *javaOutput:
		out = &publicJava{v.Task, v.Input, v.Surface, v.Slots, string(v.Facts)}
	}
	return encodePack(kind, out)
}

func encodePack(kind string, value any) ([]byte, error) {
	// The reader needs identity, locations, names and kinds. Keep resolver
	// inputs such as raw snippets and import lists on the builder. Repeating
	// this projection on receive rejects any nonempty unpublished fields.
	if records, ok := value.(*[]record); ok {
		for i := range *records {
			f := &(*records)[i]
			f.JavaPackageHint = ""
			for j, s := range f.Symbols {
				f.Symbols[j] = backend.Symbol{ID: s.ID, FilePath: s.FilePath, BlobSHA: s.BlobSHA,
					Language: s.Language, Kind: s.Kind, Name: s.Name, QualifiedName: s.QualifiedName, Span: s.Span}
			}
		}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxObject {
		return nil, errors.New("public pack exceeds size limit")
	}
	// encoding/json replaces malformed UTF-8 in Go strings. Preserve the
	// local index and fail instead of publishing a different symbol.
	if bytes.Contains(raw, []byte(`\ufffd`)) {
		copy := reflect.New(reflect.TypeOf(value).Elem()).Interface()
		if json.Unmarshal(raw, copy) != nil || !reflect.DeepEqual(copy, value) {
			return nil, fmt.Errorf("lossy UTF-8 conversion in %s", kind)
		}
	}
	var buf bytes.Buffer
	buf.WriteString("parts/1 " + kind + "\n")
	z, err := flate.NewWriter(&buf, flate.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err = z.Write(raw); err != nil {
		return nil, err
	}
	if err = z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func canonicalJSON(b []byte, out any) error {
	if json.Unmarshal(b, out) != nil {
		return errors.New("invalid publication JSON")
	}
	want, err := json.Marshal(out)
	if err != nil || !bytes.Equal(want, b) {
		return errors.New("noncanonical publication JSON")
	}
	return nil
}

func (v *publicationView) decode(id string, data []byte, out any) error {
	kind := packKind(out)
	payload, ok := bytes.CutPrefix(data, []byte("parts/1 "+kind+"\n"))
	if !ok || kind == "" {
		return errors.New("unknown or mismatched public object type")
	}
	r := bytes.NewReader(payload)
	z := flate.NewReader(r)
	raw, err := io.ReadAll(io.LimitReader(z, maxObject+1))
	closeErr := z.Close()
	if err != nil || closeErr != nil || len(raw) > maxObject || r.Len() != 0 {
		return errors.New("invalid or oversized compressed object")
	}
	dst := out
	var files []publicText
	var java publicJava
	switch out.(type) {
	case *[]textFile:
		dst = &files
	case *javaOutput:
		dst = &java
	}
	if json.Unmarshal(raw, dst) != nil {
		return errors.New("invalid public record")
	}
	if v.checking && v.reuse[id] != kind {
		// Re-encode the actual typed object, catching unknown fields, duplicate
		// keys, hidden extra bytes and noncanonical compressed streams.
		expected, err := encodePack(kind, dst)
		if err != nil || !bytes.Equal(expected, data) {
			return errors.New("noncanonical public record")
		}
	}
	switch p := out.(type) {
	case *[]textFile:
		*p = make([]textFile, len(files))
		for i, f := range files {
			(*p)[i] = textFile{f.Path, []byte(f.Data)}
		}
	case *javaOutput:
		*p = javaOutput{java.Task, java.Input, java.Surface, java.Slots, []byte(java.Facts)}
	}
	if v.checking {
		return v.validateRecords(out)
	}
	return nil
}
