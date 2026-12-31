package linkbundle

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/policy"
)

// texts lists every field of a type, and of the types it has, that holds
// text: "Type.Field".
func texts(t reflect.Type, seen map[reflect.Type]bool, out *[]string) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] {
		return
	}
	seen[t] = true
	for i := range t.NumField() {
		f := t.Field(i)
		ft := f.Type
		for ft.Kind() == reflect.Pointer || ft.Kind() == reflect.Slice {
			ft = ft.Elem()
		}
		switch ft.Kind() {
		case reflect.String:
			*out = append(*out, t.Name()+"."+f.Name)
		case reflect.Struct:
			texts(ft, seen, out)
		case reflect.Bool, reflect.Int:
		default:
			*out = append(*out, t.Name()+"."+f.Name+" of a kind that this test does not know")
		}
	}
}

// Every text that a bundle can carry is said to be text of a file or not.
// One that is added later has to be said too.
func TestEveryFieldIsSaidToBeTextOrNot(t *testing.T) {
	var has, said []string
	texts(reflect.TypeOf(linkserver.Bundle{}), map[reflect.Type]bool{}, &has)
	for f := range textFields {
		said = append(said, f)
	}
	sort.Strings(has)
	sort.Strings(said)
	if strings.Join(has, " ") != strings.Join(said, " ") {
		t.Errorf("the fields are\n%v\nand textFields has\n%v", has, said)
	}
}

// fill gives every field of v a value, with file for a field that names one.
func fill(v reflect.Value, file string) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem(), file)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0), file)
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).Name == "File" {
				v.Field(i).SetString(file)
			} else {
				fill(v.Field(i), file)
			}
		}
	case reflect.String:
		v.SetString("x")
	case reflect.Int:
		v.SetInt(1)
	case reflect.Bool:
		v.SetBool(true)
	}
}

// left says which fields of v, and of what it has, are still filled.
func left(v reflect.Value, out map[string]bool) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			left(v.Elem(), out)
		}
	case reflect.Slice:
		for i := range v.Len() {
			left(v.Index(i), out)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Field(i)
			if k := f.Kind(); k == reflect.String && f.String() != "" || k == reflect.Slice && f.Len() > 0 && f.Type().Elem().Kind() == reflect.String {
				out[v.Type().Name()+"."+v.Type().Field(i).Name] = true
			}
			left(f, out)
		}
	}
}

// withhold empties every field that is text, of the files that are kept
// back and of no other, and leaves what links are made of.
func TestWithhold(t *testing.T) {
	may := &policy.Policy{}
	may.Add("", config.Parse([]byte("sensitive_paths: kept/, /go.mod")))
	var b linkserver.Bundle
	fill(reflect.ValueOf(&b).Elem(), "open/a.go")
	files := []string{"kept/a.go", "open/a.go", ".env", "credentials.json", "open/.env.example", "go.mod"}
	b.Refs, b.Defs = nil, nil
	for _, file := range files {
		var s linkserver.Site
		var d linkserver.Def
		fill(reflect.ValueOf(&s).Elem(), file)
		fill(reflect.ValueOf(&d).Elem(), file)
		b.Refs, b.Defs = append(b.Refs, s), append(b.Defs, d)
	}
	b.Packages[0].Manifest, b.Requires[0].Manifest, b.Dependencies[0].Source = "go.mod", "go.mod", "go.mod"
	withhold(&b, may)
	for i, file := range files {
		shown := strings.HasPrefix(file, "open/")
		for _, v := range []any{b.Refs[i], b.Defs[i]} {
			has := map[string]bool{}
			left(reflect.ValueOf(v), has)
			name := reflect.TypeOf(v).Name()
			for field, text := range textFields {
				typ, _, _ := strings.Cut(field, ".")
				if typ != name && (name != "Def" || typ != "DefType" && typ != "Reach" && typ != "Forward" && typ != "SettingValue") {
					continue
				}
				if want := shown || !text; has[field] != want {
					t.Errorf("%s of %s: filled %v, want %v", field, file, has[field], want)
				}
			}
		}
		if d := b.Defs[i]; (d.MoreTypes != 0) != shown || d.Line == 0 || d.MoreReaches == 0 {
			t.Errorf("%s: %+v", file, d)
		}
	}
	// What a build file names is in every key, and stays.
	if len(b.Packages) != 1 || len(b.Requires) != 1 || len(b.Dependencies) != 1 || b.Packages[0].Name != "x" || b.Requires[0].Version != "x" || b.Dependencies[0].Name != "x" {
		t.Errorf("%+v %+v %+v", b.Packages, b.Requires, b.Dependencies)
	}
	if out := shownLines(may, func(string) []string { return []string{"x"} }); out("kept/a.go") != nil || out(".env") != nil || out("open/a.go") == nil || out("open/a.go") == nil {
		t.Error("shownLines")
	}
}
