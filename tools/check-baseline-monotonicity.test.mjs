import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import {
  BASELINES,
  checkBaselineDelta,
  checkRepoBaselines,
} from './check-baseline-monotonicity.mjs';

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

test('checkBaselineDelta honors web/effect-baseline.txt zero-interval/zero-async rule', () => {
  const spec = BASELINES.find((b) => b.path === 'web/effect-baseline.txt');
  const base = 'web/console/src/App.tsx\t27\t0\t3\n';
  // New file with 0 intervals and 0 async effects is allowed by check-effects.mjs contract.
  const okNew = base + 'web/console/src/CleanNew.tsx\t2\t0\t0\n';
  assert.deepEqual(checkBaselineDelta(base, okNew, spec), []);
  // New file with an async effect or interval is refused.
  const badNew = base + 'web/console/src/AsyncNew.tsx\t2\t0\t1\n';
  const v1 = checkBaselineDelta(base, badNew, spec);
  assert.equal(v1.length, 1);
  assert.match(v1[0], /added new baseline entry "web\/console\/src\/AsyncNew.tsx"/u);
  // Existing file growing even pure effects count is refused.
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

test('checkRepoBaselines compares branch commits and uncommitted edits against merge-base main', () => {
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

    // Feature branch shrinks baseline -> PASS.
    git('checkout', '-b', 'feature');
    writeFileSync(join(dir, rel), 'internal/app/x\tBig\t40\t120\n');
    git('add', '.');
    git('commit', '-m', 'shrink');
    const shrunk = checkRepoBaselines(dir, { env: {} });
    assert.equal(shrunk.status, 0);
    assert.equal(shrunk.checked, 1);

    // Feature branch commits a new baseline entry -> FAIL.
    writeFileSync(join(dir, rel), 'internal/app/x\tBig\t40\t120\ninternal/app/y\tNewGod\t45\t100\n');
    git('add', '.');
    git('commit', '-m', 'cheat add');
    const cheated = checkRepoBaselines(dir, { env: {} });
    assert.equal(cheated.status, 1);
    assert.equal(cheated.violations.length, 1);
    assert.match(cheated.violations[0], /NewGod/u);

    // Deleting the baseline file completely (all debt retired) -> PASS.
    rmSync(join(dir, rel));
    const retired = checkRepoBaselines(dir, { env: {} });
    assert.equal(retired.status, 0);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
