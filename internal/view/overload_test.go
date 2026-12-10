package view

import (
	"reflect"
	"testing"
)

func TestParamTypes(t *testing.T) {
	for _, tc := range []struct {
		sig, name string
		want      []string
	}{
		{"void encode(final byte[] in, int inPos, final int inAvail, final Context context)", "encode", []string{"byte[]", "int", "int", "Context"}},
		{"public byte[] encode(byte[] pArray)", "encode", []string{"byte[]"}},
		{"Object encode(Object obj) throws EncoderException", "encode", []string{"Object"}},
		{"T encode(T value)", "encode", []string{"*"}},
		{"String join(java.util.List<String> parts, String... sep)", "join", []string{"List", "String[]"}},
		{"encode(value: Uint8Array): string", "encode", []string{"Uint8Array"}},
		{"fun send(msg: Message?, retries: Int = 3)", "send", []string{"Message", "Int"}},
		{"func (i *RSAIdentity) Unwrap(stanzas []*age.Stanza) ([]byte, error)", "Unwrap", []string{"[]*Stanza"}},
		{"void run()", "run", []string{}},
	} {
		got, ok := ParamTypes(tc.sig, tc.name)
		if !ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParamTypes(%q) = %v, %v; want %v", tc.sig, got, ok, tc.want)
		}
	}
}

func TestPickOverloads(t *testing.T) {
	members := []string{
		"byte[] encode(byte[] pArray)",
		"byte[] encode(byte[] pArray, int offset, int length)",
		"Object encode(Object obj)",
		"abstract void encode(byte[] pArray, int i, int length, Context context)",
	}
	if got := PickOverloads("encode", "void encode(final byte[] in, int inPos, final int inAvail, final Context context)", members); !reflect.DeepEqual(got, []int{3}) {
		t.Errorf("4-arg impl picks %v, want [3]", got)
	}
	if got := PickOverloads("encode", "public Object encode(final Object obj)", members); !reflect.DeepEqual(got, []int{2}) {
		t.Errorf("Object impl picks %v, want [2]", got)
	}
	// Unknown types of the right arity: every one of that arity.
	if got := PickOverloads("encode", "byte[] encode(Buffer b)", members); !reflect.DeepEqual(got, []int{0, 2}) {
		t.Errorf("same-arity fallback picks %v, want [0 2]", got)
	}
	// One member: kept whatever its parameters say.
	if got := PickOverloads("Unwrap", "Unwrap(s []*age.Stanza)", []string{"Unwrap(s []*Stanza)"}); !reflect.DeepEqual(got, []int{0}) {
		t.Errorf("single member picks %v", got)
	}
}
