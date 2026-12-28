package core

import "testing"

func TestCallerContract(t *testing.T) {
	for _, tc := range []struct {
		lang, kind, before, after string
		same                      bool
	}{
		{"csharp", "method", "internal static IEnumerable<P> Get(this Type type)", "internal static IEnumerable<P> Get([DynamicallyAccessedMembers(T.Public | T.All)] this Type type)", true},
		{"csharp", "method", "public void F(int[] a, string s)", "public void F( int[] a,\n    [NotNull] string s )", true},
		{"csharp", "method", "public void F(string s)", "public void F([Optional][NotNull] string s)", false},
		{"csharp", "method", "public void F([Optional] string s)", "public void F([Optional][NotNull] string s)", true},
		{"csharp", "method", "public void F([CallerMemberName] string s)", "public void F(string s)", false},
		{"csharp", "method", "[Obsolete(\"use, G(x)\", true)] public void F()", "public void F()", false},
		{"csharp", "constructor", "public A(int x) : this(x, null)", "public A(int x)", true},
		{"csharp", "constructor", "public A(int x) : base(\"a)\")", "public A(int x, int y) : base(x)", false},
		{"csharp", "method", "public Task F(int x)", "public async Task F(int x)", true},
		{"csharp", "method", "public L WithProperty(string name, object value, bool d = false)", "public L WithProperty(string name, object? value, bool d = false)", true},
		{"csharp", "method", "void F(int x)", "void F(int? x)", false},
		{"csharp", "method", "void F(DateTime x)", "void F(DateTime? x)", false},
		{"csharp", "method", "void F(IOMode? x)", "void F(IOMode x)", false}, // an enum may be named so
		{"csharp", "method", "string F(int x)", "string? F(int x)", false},
		{"csharp", "method", "void F(Func<int, int> x)", "void F(Func<int?, int> x)", false},
		{"csharp", "method", "void F(Func<int, int> x)", "void F(Func<int, int>? x)", false}, // it could be a type of one's own
		{"csharp", "method", "void F(out string s)", "void F(out string? s)", false},
		{"csharp", "method", "void F(ref string? s)", "void F(ref string s)", false},
		{"csharp", "method", "void F(object? s, int n)", "void F(object s, int n)", false},
		{"csharp", "method", "void F(int[] a, IEnumerable<string> b)", "void F(int[]? a, IEnumerable<string>? b)", true},
		{"csharp", "method", "void F(IFormatProvider p = null)", "void F(IFormatProvider? p = null)", true},
		{"csharp", "method", "void F(int x = 1)", "void F(int x)", false},
		{"csharp", "method", "void F(string s = \" \")", "void F(string s = \"\")", false},
		{"csharp", "method", "void F(string s = \"a  b\")", "void F(string s = \"a b\")", false},
		{"csharp", "method", "void F(string s = \" \", int  y)", "async void F(string s = \" \", int y)", true},
		{"csharp", "method", "void F(string s = @\"\\\")", "void F(string s = @\"\")", false},
		{"csharp", "method", "void F(int x)", "void F(int y)", false}, // by name
		{"csharp", "method", "internal void F(int x)", "void F(int x)", false},
		{"csharp", "method", "public virtual void F()", "public void F()", false},
		{"csharp", "method", "public override void F()", "public void F()", false},
		{"csharp", "method", "public virtual void F()", "public new virtual void F()", false},
		{"csharp", "method", "public ref int F(int x)", "public ref readonly int F(int x)", false},
		{"csharp", "method", "public static void F()", "public void F()", false},
		{"csharp", "method", "public int F() => a[1];", "public int F() { return 2; }", true},
		{"csharp", "method", "public (int a, int b) F(string f = \"{0}\", int y = 1)", "public (int a, int b) F(string f = \"{0}\", string y = \"1\")", false},
		{"csharp", "method", "public (int a, int b) F(int y)", "public (int a, long b) F(int y)", false},
		{"csharp", "method", "public (int a, int b) F(int y)", "public async (int a, int b) F([NotNull] int y)", true},
		{"csharp", "method", "public void F<T>(T x) where T : new()", "public void F<T>(T x)", false},
		{"csharp", "property", "public int Count { get { return _count; } }", "public int Count { get; }", true},
		{"csharp", "property", "public bool IsEmpty { get { return _under == null; } }", "public bool IsEmpty => _under == null;", true},
		{"csharp", "property", "public int Count { get; set; }", "public int Count { get; }", false},
		{"csharp", "property", "public int Count { get; set; }", "public int Count { get; private set; }", false},
		{"csharp", "property", "public int Count { get => F(\";\"); set { x = value; } }", "public int Count { get; set; } = 5;", true},
		{"csharp", "property", "public override int Count { get; }", "public int Count { get; }", false},
		{"csharp", "property", "public int Count", "public int Count { get; }", false}, // it does not say
		{"csharp", "class", "public class A : B", "public sealed class A : B", false},
		{"java", "method", "public void f(String s, List<String> l)", "public synchronized void f(String s,  List<String> l)", true},
		{"java", "method", "public void f(@Nullable String s)", "public void f(@NonNull String s)", false},
		{"java", "method", "public void f(String s)", "public void f(String s) throws IOException", false},
		{"java", "method", "public void f()", "public final void f()", false},
		{"java", "field", "String SEP = \", \"", "String SEP = \",\"", false},
		{"java", "method", "void f(int x)", "void f(long x)", false},
		{"kotlin", "method", "override fun f(x: Int): Int", "fun f(x: Int): Int", false},
		{"kotlin", "method", "@JvmOverloads fun f(x: Int = 1): Int", "fun f(x: Int = 1): Int", false},
		{"kotlin", "method", "fun f(x: Int): Int", "suspend fun f(x: Int): Int", false},
		{"typescript", "constructor", "constructor(public a: A)", "constructor(a: A)", false},
		{"typescript", "method", "f(x: number)", "f(x?: number)", false},
		{"typescript", "function", "function f(m: \"a b\")", "function f(m: \"a  b\")", false},
		{"python", "function", "def f(a, b):", "def f(a,  b):", true},
		{"python", "function", "def f(sep=' '):", "def f(sep=''):", false},
		{"python", "function", "def f(d=(1,)):", "def f(d=(1)):", false},
		{"python", "function", "def f(a, b):", "async def f(a, b):", false},
		{"rust", "function", "fn f() -> (i32,)", "fn f() -> (i32)", false},
		{"rust", "function", "fn f(a: &str)", "fn f(a: &mut str)", false},
	} {
		if got := sameCallerContract(tc.lang, tc.kind, tc.before, tc.after); got != tc.same {
			t.Errorf("%s:\n  %s\n  %s\nsame: %v, want %v\n  %q\n  %q", tc.lang, tc.before, tc.after, got, tc.same, callerContract(tc.lang, tc.kind, tc.before), callerContract(tc.lang, tc.kind, tc.after))
		}
	}
}

func FuzzCallerContract(f *testing.F) {
	for _, s := range []string{"public int F([A(\"x\")] int[] a = {1}) : base(1) => 2;", "@A(b) f(<T>(x: 'a') => void): x", "{ get { ) } set => \"", "(((", "\"", "[[", "'\\", "a,b)"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		for _, l := range []string{"csharp", "java", "kotlin", "typescript", "python"} {
			for _, k := range []string{"method", "property", "constructor"} {
				callerContract(l, k, s)
			}
		}
	})
}
