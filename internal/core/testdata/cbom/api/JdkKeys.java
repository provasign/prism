// Lists every public or protected type and member that java.base declares
// in the CBOM's Java scope (java.security*, javax.crypto*, javax.net.ssl*),
// as grove keys them: jvm:<package>#<Type>[.<Nested>].<member>, a
// constructor as <Type>.<Type>. Run: java JdkKeys.java > jdk-keys.txt
import java.lang.reflect.*;
import java.net.URI;
import java.nio.file.*;
import java.util.*;

public class JdkKeys {
    public static void main(String[] a) throws Exception {
        TreeSet<String> out = new TreeSet<>();
        FileSystem jrt = FileSystems.getFileSystem(URI.create("jrt:/"));
        Path base = jrt.getPath("/modules/java.base");
        try (var walk = Files.walk(base)) {
            for (Path p : (Iterable<Path>) walk::iterator) {
                String rel = base.relativize(p).toString();
                if (!rel.endsWith(".class") || rel.endsWith("module-info.class") || rel.endsWith("package-info.class")) continue;
                String cn = rel.substring(0, rel.length() - 6).replace('/', '.');
                String pkg = cn.substring(0, cn.lastIndexOf('.'));
                if (!(in(pkg, "java.security") || in(pkg, "javax.crypto") || in(pkg, "javax.net.ssl"))) continue;
                Class<?> c;
                try { c = Class.forName(cn, false, null); } catch (Throwable t) { continue; }
                if (!visible(c)) continue;
                String type = c.getName().substring(pkg.length() + 1).replace('$', '.');
                String k = "jvm:" + pkg + "#" + type;
                out.add(k);
                for (Field f : c.getDeclaredFields()) if (open(f.getModifiers()) && !f.isSynthetic()) out.add(k + "." + f.getName());
                for (Method m : c.getDeclaredMethods()) if (open(m.getModifiers()) && !m.isSynthetic() && !m.isBridge()) out.add(k + "." + m.getName());
                for (Constructor<?> m : c.getDeclaredConstructors()) if (open(m.getModifiers()) && !c.isEnum() && !c.isInterface()) out.add(k + "." + c.getSimpleName());
            }
        }
        out.forEach(System.out::println);
    }
    static boolean in(String pkg, String root) { return pkg.equals(root) || pkg.startsWith(root + "."); }
    static boolean open(int m) { return Modifier.isPublic(m) || Modifier.isProtected(m); }
    static boolean visible(Class<?> c) {
        for (Class<?> x = c; x != null; x = x.getDeclaringClass()) {
            if (x.isAnonymousClass() || x.isLocalClass() || !open(x.getModifiers())) return false;
        }
        return true;
    }
}
