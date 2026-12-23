// The project's TypeScript (webapp/package.json pins it), for the check
// scripts beside this file.
//
// TypeScript 7 is a program of its own, and what a script calls as a function
// here is a question put to it over one connection, opened when this file is
// first imported and gone when the script ends.

import {createRequire} from 'node:module';

const require = createRequire(new URL('../webapp/package.json', import.meta.url));
const {API, JsxEmit, ModuleKind, ScriptKind, ScriptTarget} = require('typescript/sync');

export {JsxEmit, ModuleKind, ScriptTarget};
export const syntax = require('typescript/ast/is');

const api = new API();

// One file with its types taken out, and nothing in it checked.
export const transpileModule = (source, options) => api.transpileModule(source, options);

// The syntax tree of one .tsx file.
export const parseTsx = (file, source) => api.createSourceFile(file, source, {scriptKind: ScriptKind.TSX}).sourceFile;
