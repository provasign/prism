// Export trusted local project references. Do not run package scripts or emit.
const path = require("node:path");
const fs = require("node:fs");
const crypto = require("node:crypto");
const ts = require(process.env.PRISM_PARTS_TYPESCRIPT ||
  path.resolve(__dirname, "../../bin/node_modules/typescript/lib/typescript.js"));
if (process.argv.length < 4) throw Error("usage: node scripts/parts/ts-context.cjs REPO tsconfig.json [...]");
const root = fs.realpathSync(process.argv[2]);
const targets = new Map(), owners = new Set(), visiting = new Set();
const solutions = {};
function local(file) {
  const rel = path.relative(root, fs.realpathSync(file));
  if (rel === ".." || rel.startsWith("../") || path.isAbsolute(rel)) throw Error("outside project root: " + file);
  return rel;
}
function fail(d) { throw Error(ts.flattenDiagnosticMessageText(d.messageText, "\n")); }
function visit(file) {
  const name = local(file);
  if (targets.has(name)) return [name];
  if (visiting.has(name)) throw Error("cyclic project references at " + name);
  visiting.add(name);
  const inputs = {};
  const config = ts.getParsedCommandLineOfConfigFile(file, {}, {
    ...ts.sys, onUnRecoverableConfigFileDiagnostic: fail,
    readFile(f) {
      const text = ts.sys.readFile(f);
      if (text !== undefined) inputs[local(f)] = crypto.createHash("sha256").update(fs.readFileSync(f)).digest("hex");
      return text;
    }
  });
  for (const d of config.errors) fail(d);
  const depends = (config.projectReferences || []).flatMap(ref => visit(ts.resolveProjectReferencePath(ref)));
  visiting.delete(name);
  const files = config.fileNames.map(local).sort();
  if (!files.length) {
    Object.assign(solutions, inputs);
    return depends;
  }
  for (const f of files) {
    if (owners.has(f)) throw Error("overlapping project input: " + f);
    owners.add(f);
  }
  targets.set(name, {language:"typescript", name, project:name, files, depends, inputs});
  return [name];
}
for (const file of process.argv.slice(3)) visit(path.resolve(root,file));
if (!targets.size) throw Error("no source projects");
for (const t of targets.values()) Object.assign(t.inputs,solutions);
console.log(JSON.stringify({version:1, targets:[...targets.values()]}, null, 2));
