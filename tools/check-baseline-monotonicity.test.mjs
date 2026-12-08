import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import {
  BASELINES,
  checkBaselineDelta,
  checkRepoBaselines,
} from './check-baseline-monotonicity.mjs';

const REPO_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..');

test('checkBaselineDelta refuses added entries and raised ceilings on tab baselines', () => {
  const spec = { path: 'internal/config/testdata/struct-size-baseline.txt', format: 'tab', keyCols: 2, numCols: [2, 3] };
  const base = [
    '# header',
    'internal/app/a\tAlpha\t40\t120',
    'internal/app/b\tBeta\t50\t100',
  ].join('\n') + '\n';
  const current = [
    '# header',
    'internal/app/a\tAlpha\t40\t125',
    'internal/app/b\tBeta\t45\t100',
    'internal/app/c\tGamma\t42\t100',
  ].join('\n') + '\n';
  const violations = checkBaselineDelta(base, current, spec);
  assert.equal(violations.length, 2);
  assert.match(violations[0], /raised ceiling for "internal\/app\/a\tAlpha" \(column 4\) from 120 to 125/u);
  assert.match(violations[1], /added new baseline entry "internal\/app\/c\tGamma"/u);
});

test('checkBaselineDelta uses exact BigInt comparison past Number.MAX_SAFE_INTEGER', () => {
  const spec = { path: 'internal/config/testdata/file-size-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] };
  const base = 'internal/app/big.go\t9007199254740992\n';
  const grown = 'internal/app/big.go\t9007199254740993\n';
  const violations = checkBaselineDelta(base, grown, spec);
  assert.equal(violations.length, 1);
  assert.match(violations[0], /from 9007199254740992 to 9007199254740993/u);
});

test('checkBaselineDelta allows shrinking ceilings and deleting entries', () => {
  const spec = { path: 'internal/config/testdata/reexport-alias-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] };
  const base = [
    'internal/app/orchestrator\t448',
    'internal/adapters/store\t217',
  ].join('\n') + '\n';
  const current = 'internal/app/orchestrator\t120\n';
  assert.deepEqual(checkBaselineDelta(base, current, spec), []);
});

test('checkBaselineDelta enforces set baselines strictly (layer & legacy imports)', () => {
  const layerSpec = { path: 'internal/config/testdata/layer-baseline.txt', format: 'set', separator: 'space' };
  const base = 'internal/app internal/adapters/store\n';
  const grown = 'internal/app internal/adapters/store\ninternal/app internal/adapters/newpkg\n';
  const violations = checkBaselineDelta(base, grown, layerSpec);
  assert.equal(violations.length, 1);
  assert.match(violations[0], /added new baseline entry "internal\/app internal\/adapters\/newpkg"/u);
  assert.deepEqual(checkBaselineDelta(base, '', layerSpec), []);
});

test('checkBaselineDelta enforces mirror-test-baseline.json per file and per pattern', () => {
  const spec = BASELINES.find((b) => b.path === 'web/console/mirror-test-baseline.json');
  const base = JSON.stringify({
    version: 1,
    total: 1,
    files: { 'a.test.mjs': { count: 1, patterns: { 'const x': 1 } } },
  });
  // Shrinking to 0 passes.
  assert.deepEqual(checkBaselineDelta(base, JSON.stringify({ version: 1, total: 0, files: {} }), spec), []);
  // Swapping a pattern while keeping total=1 and count=1 still fails.
  const swapped = JSON.stringify({
    version: 1,
    total: 1,
    files: { 'a.test.mjs': { count: 1, patterns: { 'let y': 1 } } },
  });
  const vSwap = checkBaselineDelta(base, swapped, spec);
  assert.equal(vSwap.length, 1);
  assert.match(vSwap[0], /added new pattern/u);
  // Adding a new file fails.
  const newFile = JSON.stringify({
    version: 1,
    total: 2,
    files: {
      'a.test.mjs': { count: 1, patterns: { 'const x': 1 } },
      'b.test.mjs': { count: 1, patterns: { 'useEffect': 1 } },
    },
  });
  const vNew = checkBaselineDelta(base, newFile, spec);
  assert.ok(vNew.some((v) => /raised total from 1 to 2/u.test(v)));
  assert.ok(vNew.some((v) => /added new baseline file "b\.test\.mjs"/u.test(v)));
});

test('checkBaselineDelta honors web/effect-baseline.txt zero-interval/zero-async rule', () => {
  const spec = BASELINES.find((b) => b.path === 'web/effect-baseline.txt');
  const base = 'web/console/src/App.tsx\t27\t0\t3\n';
  const okNew = base + 'web/console/src/CleanNew.tsx\t2\t0\t0\n';
  assert.deepEqual(checkBaselineDelta(base, okNew, spec), []);
  const badNew = base + 'web/console/src/AsyncNew.tsx\t2\t0\t1\n';
  const v1 = checkBaselineDelta(base, badNew, spec);
  assert.equal(v1.length, 1);
  assert.match(v1[0], /added new baseline entry "web\/console\/src\/AsyncNew.tsx"/u);
  const grownExisting = 'web/console/src/App.tsx\t28\t0\t3\n';
  const v2 = checkBaselineDelta(base, grownExisting, spec);
  assert.equal(v2.length, 1);
  assert.match(v2[0], /raised ceiling for "web\/console\/src\/App.tsx"/u);
});

test('checkBaselineDelta rejects malformed, duplicate, and whitespace-padded baseline lines', () => {
  const spec = { path: 'internal/config/testdata/file-size-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] };
  const base = 'internal/app/a.go\t1100\n';
  const bad = [
    'internal/app/a.go \t1050',
    'internal/app/a.go\t1050',
    'internal/app/a.go\t1040',
    'internal/app/b.go\tnotanumber',
  ].join('\n') + '\n';
  const violations = checkBaselineDelta(base, bad, spec);
  assert.ok(violations.some((v) => /whitespace-padded key/u.test(v)));
  assert.ok(violations.some((v) => /duplicate baseline key/u.test(v)));
  assert.ok(violations.some((v) => /non-integer ceiling/u.test(v)));
});

test('checkRepoBaselines catches branch growth, staged-only growth, symlinks, deletion, and CI missing base', () => {
  const dir = mkdtempSync(join(tmpdir(), 'clawdline-baseline-mono-'));
  try {
    const git = (...args) => execFileSync('git', args, { cwd: dir, encoding: 'utf8' });
    git('init', '-b', 'main');
    git('config', 'user.email', 'test@example.com');
    git('config', 'user.name', 'Test');
    const rel = 'internal/config/testdata/struct-size-baseline.txt';
    mkdirSync(join(dir, 'internal/config/testdata'), { recursive: true });
    writeFileSync(join(dir, rel), 'internal/app/x\tBig\t40\t150\n');
    git('add', '.');
    git('commit', '-m', 'base');

    // CI with unresolvable GITHUB_BASE_REF fails closed with status 2.
    const ciMissing = checkRepoBaselines(dir, { env: { CI: 'true', GITHUB_BASE_REF: 'nonexistent' } });
    assert.equal(ciMissing.status, 2);

    // Feature branch shrinks baseline -> PASS.
    git('checkout', '-b', 'feature');
    writeFileSync(join(dir, rel), 'internal/app/x\tBig\t40\t120\n');
    git('add', '.');
    git('commit', '-m', 'shrink');
    const shrunk = checkRepoBaselines(dir, { env: {} });
    assert.equal(shrunk.status, 0);
    assert.equal(shrunk.checked, 1);

    // Staged growth hidden behind a reverted working tree -> FAIL via [index].
    writeFileSync(join(dir, rel), 'internal/app/x\tBig\t40\t151\n');
    git('add', rel);
    writeFileSync(join(dir, rel), 'internal/app/x\tBig\t40\t120\n');
    const stagedCheat = checkRepoBaselines(dir, { env: {} });
    assert.equal(stagedCheat.status, 1);
    assert.ok(stagedCheat.violations.some((v) => v.includes('[index]') && v.includes('from 150 to 151')));
    git('checkout', '--', rel);
    git('reset', 'HEAD', '--', rel);

    // Replacing a baseline file with a symlink -> FAIL.
    writeFileSync(join(dir, 'decoy.txt'), 'internal/app/x\tBig\t40\t120\n');
    rmSync(join(dir, rel));
    symlinkSync(join(dir, 'decoy.txt'), join(dir, rel));
    const sym = checkRepoBaselines(dir, { env: {} });
    assert.equal(sym.status, 1);
    assert.ok(sym.violations.some((v) => /symlink/u.test(v)));

    // Deleting a registered baseline file -> FAIL (keep empty/header-only file instead).
    rmSync(join(dir, rel));
    const deleted = checkRepoBaselines(dir, { env: {} });
    assert.equal(deleted.status, 1);
    assert.ok(deleted.violations.some((v) => /missing/u.test(v)));
    // Empty file passes (all debt retired).
    writeFileSync(join(dir, rel), '# all retired\n');
    const retired = checkRepoBaselines(dir, { env: {} });
    assert.equal(retired.status, 0);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('BASELINES covers every code-shape and debt baseline file in the repository', () => {
  const registered = new Set(BASELINES.map((b) => b.path));
  const discovered = [];
  for (const name of readdirSync(join(REPO_ROOT, 'internal/config/testdata'))) {
    if (name.endsWith('-baseline.txt')) discovered.push(`internal/config/testdata/${name}`);
  }
  for (const name of readdirSync(join(REPO_ROOT, 'web'))) {
    if (name.endsWith('-baseline.txt')) discovered.push(`web/${name}`);
  }
  discovered.push('web/console/mirror-test-baseline.json');
  for (const rel of discovered) {
    assert.ok(registered.has(rel), `baseline file ${rel} is missing from BASELINES in tools/check-baseline-monotonicity.mjs`);
  }
});
