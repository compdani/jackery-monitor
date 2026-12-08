// Checks the TypeScript mirrors of Go wire structs against the shared golden
// contract (internal/server/testdata/wire_contract.json). The Go side is
// checked by TestWireContractKeys in internal/server/wire_contract_test.go.
//
//   node --test tests/wire_contract.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

const root = join(dirname(fileURLToPath(import.meta.url)), '..');
const contract = JSON.parse(
  readFileSync(join(root, 'internal/server/testdata/wire_contract.json'), 'utf8'),
);

/** Drops comments and string/template contents so braces inside them don't count. */
function stripNoise(src) {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, (m) => m.replace(/[^\n]/g, ' '))
    .replace(/\/\/[^\n]*/g, '')
    .replace(/'(?:\\.|[^'\\\n])*'|"(?:\\.|[^"\\\n])*"|`(?:\\.|[^`\\])*`/g, (m) =>
      m.replace(/[^\n]/g, ' '),
    );
}

/**
 * Top-level member keys of `export type <name> = { ... }` in a TS file.
 * Returns { keys, indexSignature } so an open type is reported, not ignored.
 */
export function typeKeys(file, name) {
  const src = stripNoise(readFileSync(join(root, file), 'utf8'));
  const head = new RegExp(`export type ${name}\\s*=\\s*\\{`).exec(src);
  assert.ok(head, `${file}: export type ${name} = { ... } not found`);
  let depth = 0;
  let i = head.index + head[0].length - 1;
  let member = '';
  const keys = [];
  let indexSignature = false;
  const flush = () => {
    const m = /^\s*(?:readonly\s+)?([A-Za-z_$][\w$]*|'[^']*'|"[^"]*")\??\s*:/.exec(member);
    if (m) keys.push(m[1].replace(/^['"]|['"]$/g, ''));
    else if (/^\s*\[/.test(member)) indexSignature = true;
    member = '';
  };
  for (; i < src.length; i++) {
    const c = src[i];
    if (c === '{' || c === '(' || c === '[' || c === '<') {
      if (depth === 1 && c !== '{') member += c;
      depth++;
      if (depth === 1) continue;
    } else if (c === '}' || c === ')' || c === ']' || (c === '>' && src[i - 1] !== '=')) {
      depth--;
      if (depth === 0) break;
    } else if (depth === 1 && (c === ';' || c === ',' || c === '\n')) {
      if (member.trim()) flush();
      member = '';
      continue;
    }
    if (depth >= 1) member += depth === 1 ? c : '';
  }
  if (member.trim()) flush();
  return { keys: [...new Set(keys)].sort(), indexSignature };
}

for (const [name, spec] of Object.entries(contract)) {
  test(`${name} (${spec.ts}) matches ${spec.go}`, () => {
    const [file, typeName] = spec.ts.split('#');
    const { keys, indexSignature } = typeKeys(file, typeName);
    assert.equal(indexSignature, false, `${typeName} must be a closed type (no index signature)`);
    assert.deepEqual(
      keys,
      [...spec.keys].sort(),
      `${typeName} keys drifted from the Go struct ${spec.go}; update ${file} or the Go struct, ` +
        'then go test ./internal/server -run TestWireContractKeys -update-wire-contract',
    );
  });
}

test('parser sees nested object keys only at the top level', () => {
  const { keys } = typeKeys('ui/src/lib/types.ts', 'StatusSnapshot');
  assert.ok(keys.includes('telemetry') && keys.includes('cloud'));
  assert.ok(!keys.includes('today'), 'energy.today must not leak to the top level');
  assert.ok(!keys.includes('devices'), 'cloud.devices must not leak to the top level');
});
