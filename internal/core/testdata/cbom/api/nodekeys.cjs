// Lists every export of node:crypto and node:tls (@types/node), with the
// members each class, interface and namespace declares, and the WebCrypto
// interfaces of TypeScript's lib.dom (grove keys them under node:crypto),
// as grove keys them: npm:node:crypto#<Name>[.<member>]. Run from a
// directory whose node_modules holds typescript and @types/node:
//   node nodekeys.cjs > node-keys.txt
const ts = require(require.resolve("typescript", { paths: [process.cwd()] }));
const path = require("path");
const fs = require("fs");
const dir = fs.mkdtempSync(path.join(require("os").tmpdir(), "nodekeys-"));
const entry = path.join(dir, "a.ts");
fs.writeFileSync(entry, 'import * as c from "node:crypto";\nimport * as t from "node:tls";\nexport { c, t };\n');
const program = ts.createProgram([entry], {
  lib: ["lib.es2022.d.ts", "lib.dom.d.ts"], types: ["node"], typeRoots: [path.join(process.cwd(), "node_modules/@types")],
  moduleResolution: ts.ModuleResolutionKind.Node10, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022,
});
const checker = program.getTypeChecker();
const out = new Set();
const resolve = (s) => (s.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(s) : s);
function members(sym, prefix, depth) {
  out.add(prefix);
  if (depth > 3) return;
  const s = resolve(sym);
  for (const table of [s.members, s.exports]) {
    if (!table) continue;
    table.forEach((m, name) => {
      if (name === "__constructor" || name === "__call" || name === "__index" || name.startsWith("__")) return;
      if (name === "prototype") return;
      const r = resolve(m);
      if (r.flags & (ts.SymbolFlags.Class | ts.SymbolFlags.Interface | ts.SymbolFlags.Namespace | ts.SymbolFlags.Enum)) {
        members(r, prefix + "." + name, depth + 1);
      } else {
        out.add(prefix + "." + name);
      }
    });
  }
}
function moduleExports(spec, key) {
  const sf = program.getSourceFile(entry);
  const decl = sf.statements.find((st) => ts.isImportDeclaration(st) && st.moduleSpecifier.text === spec);
  const mod = checker.getSymbolAtLocation(decl.moduleSpecifier);
  for (const e of checker.getExportsOfModule(mod)) {
    members(e, "npm:" + key + "#" + e.name, 0);
  }
}
moduleExports("node:crypto", "node:crypto");
moduleExports("node:tls", "node:tls");
for (const name of ["Crypto", "SubtleCrypto", "CryptoKey", "CryptoKeyPair"]) {
  const s = checker.resolveName(name, undefined, ts.SymbolFlags.Type, false);
  if (s) members(s, "npm:node:crypto#" + name, 0);
}
out.add("npm:node:crypto#crypto");
[...out].sort().forEach((k) => console.log(k));
fs.rmSync(dir, { recursive: true });
