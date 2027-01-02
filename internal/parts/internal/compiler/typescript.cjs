// Read only the explicit compilation closure and the compiler's own lib files.
// No project plugins, user tsconfig evaluators, package scripts or emit step.
const ts = require(process.argv[1]);
const fs = require("node:fs");
const path = require("node:path");
const {files, targets, owned, configs} = JSON.parse(fs.readFileSync(0, "utf8"));
const options = {
  target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext,
  moduleResolution: ts.ModuleResolutionKind.Bundler,
  jsx: ts.JsxEmit.Preserve, allowJs: true, checkJs: true, noEmit: true,
  types: [], skipLibCheck: true
};
const host = ts.createCompilerHost(options);
const root = "/parts/";
const sources = new Map(Object.entries(files).map(([file, text]) => [root + file, text]));
for (const [i,t] of targets.entries()) {
  if (t.ambient) sources.set("/ambient/" + i + ".d.ts", t.ambient);
}
// TypeScript spells host paths with forward slashes even on Windows.
// Keep the virtual source tree POSIX and compare real library paths natively.
const lib = path.dirname(path.resolve(ts.getDefaultLibFilePath(options)));
const dirs = new Set();
for (const file of sources.keys()) {
  for (let dir = path.posix.dirname(file); dir !== "/"; dir = path.posix.dirname(dir)) dirs.add(dir);
}
const library = f => path.dirname(path.resolve(f)) === lib && /^lib[\w.-]*\.d\.ts$/.test(path.basename(f));
host.getCurrentDirectory = () => root;
host.fileExists = f => sources.has(f) || (library(f) && fs.existsSync(f));
host.readFile = f => sources.get(f) ?? (library(f) ? ts.sys.readFile(f) : undefined);
host.directoryExists = d => dirs.has(d) || path.resolve(d) === lib;
host.getDirectories = () => [];
host.realpath = f => f;
host.getSourceFile = (f, version) => {
  const text = host.readFile(f);
  if (text !== undefined) return ts.createSourceFile(f, text, version, true);
};
function projectProgram() {
  for (const [name,text] of Object.entries(configs)) sources.set(root+name,text);
  const parsed = new Map();
  const fail = d => {throw Error(ts.flattenDiagnosticMessageText(d.messageText,"\n"));};
  for (const t of targets) {
    const file = root + t.project;
    const cmd = ts.getParsedCommandLineOfConfigFile(file, {}, {
      ...host, useCaseSensitiveFileNames:true, onUnRecoverableConfigFileDiagnostic:fail,
      readDirectory: () => t.files.map(f => root+f)
    });
    for (const d of cmd.errors) fail(d);
    cmd.fileNames = t.files.map(f => root + f);
    const refs = (cmd.projectReferences || []).map(ts.resolveProjectReferencePath);
    if (JSON.stringify(refs) !== JSON.stringify((t.depends||[]).map(n=>root+n))) {
      throw Error("project references changed for " + t.name + ", re-export the model");
    }
    parsed.set(file,cmd);
  }
  const main = parsed.get(root + targets.at(-1).project);
  host.getParsedCommandLine = file => parsed.get(file);
  host.useSourceOfProjectReferenceRedirect = () => true;
  return ts.createProgram({rootNames:main.fileNames, options:main.options,
    projectReferences:main.projectReferences,host});
}
const program = targets.at(-1).project ? projectProgram() : ts.createProgram([...sources.keys()], options, host);
const errors = ts.getPreEmitDiagnostics(program).filter(d => d.category === ts.DiagnosticCategory.Error);
if (errors.length) {
  console.error(ts.formatDiagnostics(errors.slice(0, 6), host));
  process.exit(1);
}
const checker = program.getTypeChecker();
const calls = [];
const isDecl = d => ts.isFunctionDeclaration(d) || ts.isMethodDeclaration(d) ||
  ts.isArrowFunction(d) || ts.isFunctionExpression(d);
function loc(d) {
  const file = d.getSourceFile();
  if (!file.fileName.startsWith(root)) return;
  const name = (ts.isArrowFunction(d) || ts.isFunctionExpression(d)) ?
    (ts.isVariableDeclaration(d.parent) ? d.parent.name : null) : d.name;
  if (!name || !ts.isIdentifier(name)) return;
  const start = name.getStart(file);
  const line = file.getLineAndCharacterOfPosition(start).line;
  const result = {File:file.fileName.slice(root.length), Name:name.text, Line:line + 1};
  // Retain the compiler's exact identity for named nested declarations which
  // may have no standalone structural record. Keep same-line scopes distinct.
  for (let scope=d.parent; scope; scope=scope.parent) {
    if (ts.isFunctionLike(scope) || ts.isObjectLiteralExpression(scope)) {
      result.LocalColumn = Buffer.byteLength(file.text.slice(file.getLineStarts()[line],start))+1;
      break;
    }
  }
  return result;
}
for (const file of owned) {
  const src = program.getSourceFile(root + file);
  function walk(node, owner) {
    if (ts.isFunctionLike(node)) owner = isDecl(node) && node.body ? loc(node) : undefined;
    if (owner && ts.isCallExpression(node)) {
      const expr = node.expression;
      const name = ts.isPropertyAccessExpression(expr) ? expr.name : expr;
      const decl = checker.getResolvedSignature(node)?.getDeclaration();
      if (ts.isIdentifier(name) && decl && isDecl(decl) && decl.body) {
        const target = loc(decl);
        if (target) {
          const start = name.getStart(src);
          const line = src.getLineAndCharacterOfPosition(start).line;
          const col = Buffer.byteLength(src.text.slice(src.getLineStarts()[line],start)) + 1;
          calls.push({From:owner,To:target,Pos:(line+1)+":"+col});
        }
      }
    }
    ts.forEachChild(node, child => walk(child,owner));
  }
  walk(src);
}
process.stdout.write(JSON.stringify(calls));
