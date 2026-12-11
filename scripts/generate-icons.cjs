// The icon-generation tools are listed in docs/releasing.md.
const fs = require('node:fs/promises');
const path = require('node:path');
const { execFileSync } = require('node:child_process');
const sharp = require('sharp');
const { xml2js, js2xml } = require('xml-js');

const root = path.resolve(__dirname, '..');
const icons = path.join(root, 'assets', 'icons');
const web = path.join(root, 'internal', 'management', 'web');
const work = path.join(root, '_build', 'icons');
const traySizes = [16, 20, 24, 32, 40, 48, 64];

function logo(source, body, dot, pixels) {
  const document = structuredClone(source);
  const svg = document.svg;
  svg.g._attributes.fill = body;
  if (dot) {
    const circle = svg.circle._attributes;
    circle.fill = dot;
    // Keep at least three pixels across the dot on the smallest taskbars.
    const width = Number(svg._attributes.viewBox.trim().split(/\s+/)[2]);
    circle.r = Math.max(Number(circle.r), 1.5 * width / pixels);
  } else {
    delete svg.circle;
  }
  if (pixels) {
    svg._attributes.width = pixels * 4;
    svg._attributes.height = pixels * 4;
  }
  return js2xml(document, { compact: true, spaces: 2 }) + '\n';
}

async function iconFile(source, body, dot, sizes) {
  const images = await Promise.all(sizes.map(size =>
    sharp(Buffer.from(logo(source, body, dot, size))).resize(size, size).png().toBuffer()
  ));
  const directory = Buffer.alloc(6 + sizes.length * 16);
  directory.writeUInt16LE(1, 2); // ICO, followed by one directory entry per PNG.
  directory.writeUInt16LE(sizes.length, 4);
  let offset = directory.length;
  for (const [index, size] of sizes.entries()) {
    const entry = 6 + index * 16;
    directory[entry] = directory[entry + 1] = size === 256 ? 0 : size;
    directory.writeUInt16LE(1, entry + 4);
    directory.writeUInt16LE(32, entry + 6);
    directory.writeUInt32LE(images[index].length, entry + 8);
    directory.writeUInt32LE(offset, entry + 12);
    offset += images[index].length;
  }
  return Buffer.concat([directory, ...images]);
}

async function main() {
  const source = xml2js(await fs.readFile(path.join(root, 'assets', 'tinyrill-logo-dark.svg'), 'utf8'), {
    compact: true, ignoreComment: true
  });
  const darkInk = source.svg.g._attributes.fill;
  const lightInk = '#F4F4F6';
  const ready = source.svg.circle._attributes.fill;
  await fs.mkdir(work, { recursive: true });

  const app = await iconFile(source, darkInk, null, [16, 24, 32, 48, 256]);
  await fs.writeFile(path.join(work, 'tinyrill.ico'), app);
  const resources = [[1, 'tinyrill.ico']];
  // Keep the four IDs in each theme in the same order as trayArtwork.icon.
  const names = ['stopped', 'ready', 'connecting', 'failed'];
  const themes = [
    { name: 'light', first: 10, ink: darkInk, dots: ['#9A9AA3', ready, '#F59E0B', '#E11D48'] },
    { name: 'dark', first: 20, ink: lightInk, dots: ['#666670', '#34D399', '#F59E0B', '#FB7185'] }
  ];
  for (const theme of themes) {
    for (const [i, name] of names.entries()) {
      const file = 'tray-' + theme.name + '-' + name + '.ico';
      await fs.writeFile(path.join(work, file), await iconFile(source, theme.ink, theme.dots[i], traySizes));
      resources.push([theme.first + i, file]);
    }
  }
  const declarations = resources.map(([id, file]) => `${id} ICON "${file}"`);
  await fs.writeFile(path.join(work, 'tinyrill.rc'), declarations.join('\r\n') + '\r\n');
  const run = (tool, args) => execFileSync(tool, args, { cwd: work, stdio: 'inherit' });
  run(process.env.TINYRILL_RC || 'rc.exe', ['/nologo', '/fo', 'tinyrill.res', 'tinyrill.rc']);

  const objects = [];
  for (const [arch, machine] of [['amd64', 'X64'], ['arm64', 'ARM64']]) {
    const intermediate = 'tinyrill-' + arch + '.obj';
    const file = 'tinyrill_windows_' + arch + '.syso';
    run(process.env.TINYRILL_CVTRES || 'cvtres.exe', ['/nologo', '/machine:' + machine, '/out:' + intermediate, 'tinyrill.res']);
    // Go's PE linker rejects MSVC's absolute compiler-ID symbol. Keep the icon relocations.
    run(process.env.TINYRILL_OBJCOPY || 'llvm-objcopy', ['--strip-debug', '--strip-symbol=@comp.id', intermediate, file]);
    const object = await fs.readFile(path.join(work, file));
    object.writeUInt32LE(0, 4); // Remove the COFF creation timestamp for reproducible resources.
    objects.push([file, object]);
  }
  for (const [file, object] of objects) await fs.writeFile(path.join(root, file), object);
  await fs.writeFile(path.join(web, 'logo.svg'), logo(source, darkInk));
  await fs.writeFile(path.join(web, 'logo-light.svg'), logo(source, lightInk));
  await fs.writeFile(path.join(web, 'favicon.ico'), app);
  await fs.mkdir(icons, { recursive: true });
  for (const [, file] of resources) {
    await fs.rename(path.join(work, file), path.join(icons, file));
  }
}

main().catch(error => { console.error(error); process.exitCode = 1; });
