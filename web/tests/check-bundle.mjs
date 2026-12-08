import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';

const MAX_INITIAL_JS_KIB = 1150;
const MAX_FONT_KIB = 70;

const distDir = join(process.cwd(), 'dist');
const html = readFileSync(join(distDir, 'index.html'), 'utf8');

const assetRefs = new Set();
for (const match of html.matchAll(/(?:src|href)="(\/assets\/[^"]+\.js)"/g)) {
  assetRefs.add(match[1]);
}

let initialJsBytes = 0;
const initialFiles = [];
for (const ref of assetRefs) {
  const fileName = ref.replace(/^\/assets\//, '');
  if (fileName.startsWith('vendor-markdown-')) {
    throw new Error(`首屏不应同步加载 vendor-markdown：${ref}`);
  }
  const size = statSync(join(distDir, 'assets', fileName)).size;
  initialJsBytes += size;
  initialFiles.push(`${fileName} (${(size / 1024).toFixed(2)} KiB)`);
}

const fontFiles = readdirSync(join(distDir, 'assets')).filter((name) => name.endsWith('.woff2'));
let fontBytes = 0;
for (const name of fontFiles) {
  fontBytes += statSync(join(distDir, 'assets', name)).size;
}

const initialJsKiB = initialJsBytes / 1024;
const fontKiB = fontBytes / 1024;

console.log(`Initial sync JS: ${initialJsKiB.toFixed(2)} KiB [${initialFiles.join(', ')}]`);
console.log(`Web fonts (.woff2): ${fontFiles.length} files, ${fontKiB.toFixed(2)} KiB`);

if (initialJsKiB > MAX_INITIAL_JS_KIB) {
  throw new Error(`首屏同步 JS 体积超限：${initialJsKiB.toFixed(2)} KiB > ${MAX_INITIAL_JS_KIB} KiB`);
}
if (fontKiB > MAX_FONT_KIB) {
  throw new Error(`字体产物体积超限：${fontKiB.toFixed(2)} KiB > ${MAX_FONT_KIB} KiB`);
}
