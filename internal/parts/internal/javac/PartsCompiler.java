import com.sun.source.tree.*;
import com.sun.source.util.*;
import java.io.*;
import java.nio.file.*;
import java.util.*;
import javax.lang.model.element.*;
import javax.lang.model.util.*;
import javax.tools.*;

// Invoked in a private work directory. No build logic, plugins or processors.
public final class PartsCompiler {
    private final List<String> facts = new ArrayList<>(), api = new ArrayList<>();
    private final Map<String,Integer> origins = new HashMap<>();
    private Trees trees;
    private Types types;
    private Elements elements;
    private StandardJavaFileManager manager;
    private List<Path> classpath;

    private String key(ExecutableElement e) {
        StringJoiner args = new StringJoiner(",", "(", ")");
        for (var p : e.getParameters()) args.add(types.erasure(p.asType()).toString());
        return elements.getBinaryName((TypeElement)e.getEnclosingElement()) + "#"
            + e.getSimpleName() + args;
    }

    // Deliberately include private members, annotations, generics and constants.
    // The cache is conservative about declaration changes.
    private void describe(Element e, String parent) {
        if (e instanceof ModuleElement module) {
            // Directives include qualified exports and transitive requirements.
            // Do not recurse into all packages, which are analyzed separately.
            api.add("module " + module + " " + module.isOpen() + " "
                + module.getAnnotationMirrors() + " " + module.getDirectives());
            return;
        }
        String name = parent + "/" + e.getKind() + ":" + e;
        String s = name + " " + e.getModifiers() + " " + e.getAnnotationMirrors() + " " + e.asType();
        if (e instanceof TypeElement t) {
            s += " " + t.getSuperclass() + " " + t.getInterfaces() + " "
                + t.getPermittedSubclasses() + " " + t.getRecordComponents();
            for (var p : t.getTypeParameters()) s += " " + p.getBounds();
        }
        if (e instanceof VariableElement v) {
            Object c = v.getConstantValue();
            s += c == null ? " nonconstant" : " constant " + elements.getConstantExpression(c);
        }
        if (e instanceof ExecutableElement m) {
            s += " " + m.getThrownTypes() + " " + m.getDefaultValue() + " " + m.isVarArgs();
            for (var p : m.getTypeParameters()) s += " " + p.getBounds();
            for (var p : m.getParameters()) s += " " + p.getAnnotationMirrors();
        }
        api.add(s);
        for (var child : e.getEnclosedElements()) describe(child, name);
    }

    // Keep the compiler's ordered classpath slot. Two unrelated projects may
    // define the same binary name and method descriptor.
    private int origin(ExecutableElement method) {
        TypeElement type = (TypeElement)method.getEnclosingElement();
        if (trees.getPath(type) != null) return -1;  // this task
        var module = elements.getModuleOf(type);
        if (module == null) return -2;
        String name = elements.getBinaryName(type).toString();
        return origins.computeIfAbsent(module.getQualifiedName() + "/" + name, k -> {
            try {
                JavaFileManager.Location location = StandardLocation.CLASS_PATH;
                if (!module.isUnnamed()) {
                    location = manager.getLocationForModule(StandardLocation.MODULE_PATH, module.getQualifiedName().toString());
                    if (location == null) return -2;
                }
                var file = manager.getJavaFileForInput(location, name, JavaFileObject.Kind.CLASS);
                if (file != null && "file".equals(file.toUri().getScheme())) {
                    var p = Path.of(file.toUri());
                    for (int i=0; i<classpath.size(); i++) if (p.startsWith(classpath.get(i))) return i;
                }
                return -2; // external library
            } catch (IOException e) { throw new UncheckedIOException(e); }
        });
    }

    @SuppressWarnings("removal")
    private void collect(CompilationUnitTree unit, String file) {
        var pos = trees.getSourcePositions();
        new TreePathScanner<Void,String>() {
            String at(long start) {
                return unit.getLineMap().getLineNumber(start) + ":" + unit.getLineMap().getColumnNumber(start);
            }
            @Override public Void visitClass(ClassTree node, String owner) {
                return super.visitClass(node, null);
            }
            @Override public Void visitMethod(MethodTree node, String owner) {
                Element e = trees.getElement(getCurrentPath());
                if (!(e instanceof ExecutableElement method) || e.getKind()!=ElementKind.METHOD)
                    return super.visitMethod(node, null);
                String id = key(method);
                long start = pos.getStartPosition(unit, node);
                if (start >= 0) facts.add("D\t"+file+"\t"+at(start)+"\t"+id+"\t"+e.getSimpleName());
                return super.visitMethod(node, id);
            }
            @Override public Void visitMethodInvocation(MethodInvocationTree call, String owner) {
                Element e = trees.getElement(getCurrentPath());
                if (owner!=null && e instanceof ExecutableElement target && e.getKind()==ElementKind.METHOD) {
                    long start = pos.getStartPosition(unit, call);
                    var select = call.getMethodSelect();
                    if (select instanceof MemberSelectTree member)
                        start = pos.getEndPosition(unit, select) - member.getIdentifier().length();
                    int slot = origin(target);
                    if (start >= 0 && slot >= -1)
                        facts.add("C\t"+owner+"\t"+at(start)+"\t"+key(target)+"\t"+slot);
                }
                return super.visitMethodInvocation(call, owner);
            }
        }.scan(unit, null);
    }

    private void run(Path inputs, Path out, String release, List<String> flags) throws IOException {
        var compiler = ToolProvider.getSystemJavaCompiler();
        Path classes = Files.createDirectories(out.resolve("classes"));
        var sources = Files.readAllLines(out.resolve("inputs")).stream().map(inputs::resolve).toList();
        classpath = new ArrayList<>();
        List<Path> ordinary = new ArrayList<>(), modules = new ArrayList<>();
        for (String entry : Files.readAllLines(out.resolve("classpath"))) {
            boolean modular = entry.startsWith("M\t");
            Path p = Path.of(modular ? entry.substring(2) : entry);
            classpath.add(p); // Preserve exported slot order even with mixed paths.
            (modular ? modules : ordinary).add(p);
        }
        try (var fm = compiler.getStandardFileManager(null, Locale.ROOT, java.nio.charset.StandardCharsets.UTF_8)) {
            manager = fm;
            fm.setLocationFromPaths(StandardLocation.CLASS_PATH, ordinary);
            fm.setLocationFromPaths(StandardLocation.MODULE_PATH, modules);
            fm.setLocationFromPaths(StandardLocation.SOURCE_PATH, List.of(inputs));
            fm.setLocationFromPaths(StandardLocation.CLASS_OUTPUT, List.of(classes));
            var options = new ArrayList<>(List.of("-proc:none","-implicit:none","--release",release));
            options.addAll(flags);
            var errors = new DiagnosticCollector<JavaFileObject>();
            var task = (JavacTask)compiler.getTask(null, fm, errors, options, null,
                fm.getJavaFileObjectsFromPaths(sources));
            trees = Trees.instance(task);
            elements = task.getElements();
            types = task.getTypes();
            List<CompilationUnitTree> units = new ArrayList<>();
            task.parse().forEach(units::add);
            var tops = task.analyze();
            failOnErrors(errors);
            for (var top : tops) describe(top, "");
            for (var u : units) {
                Path relative = inputs.relativize(Path.of(u.getSourceFile().toUri()));
                collect(u, relative.toString().replace(File.separatorChar, '/'));
            }
            task.generate();
            failOnErrors(errors);
        }
        Collections.sort(facts);
        Collections.sort(api);
        // Snapshot records always use LF, independent of the build host.
        writeRecords(out.resolve("facts"), facts);
        writeRecords(out.resolve("api"), api);
    }

    private static void writeRecords(Path path, List<String> rows) throws IOException {
        try (var writer = Files.newBufferedWriter(path)) {
            for (String row : rows) {
                writer.write(row);
                writer.write('\n');
            }
        }
    }

    private static void failOnErrors(DiagnosticCollector<JavaFileObject> errors) throws IOException {
        for (var d : errors.getDiagnostics()) if (d.getKind()==Diagnostic.Kind.ERROR) throw new IOException(d.toString());
    }
    public static void main(String[] args) throws Exception {
        new PartsCompiler().run(Path.of(args[0]), Path.of(args[1]), args[2], Arrays.asList(args).subList(3,args.length));
    }
}
