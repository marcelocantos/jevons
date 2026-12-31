// Run node build.mjs > index.html for Pages. Keep the optional private JSON outside the repository.
import {readFileSync} from 'node:fs';
const args = process.argv.slice(2);
if (args.length > 1 || (args.length && !args[0].startsWith('--private='))) throw Error('Usage: node build.mjs [--private=FILE]');
const extra = args.length ? JSON.parse(readFileSync(args[0].slice(10),'utf8')) : {};
const template = readFileSync(new URL('tour.html',import.meta.url),'utf8');
process.stdout.write(template.replace('/*EDITION*/{}',()=>JSON.stringify(extra).replaceAll('<','\\u003c')));
