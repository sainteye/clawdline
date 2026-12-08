import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import {
  BASELINES,
  checkBaselineDelta,
  checkRepoBaselines,
  parseCLIArgs,
  resolveBaseCommit,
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

test('checkBaselineDelta propagates base.errors on tab and set baselines and validates set columns strictly', () => {
  const tabSpec = { path: 'internal/config/testdata/file-size-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] };
  const badBaseTab = 'internal/app/a.go\tnotanumber\n';
  const vTab = checkBaselineDelta(badBaseTab, 'internal/app/a.go\t1050\n', tabSpec);
  assert.ok(vTab.some((v) => v.includes('base ') && v.includes('non-integer ceiling')));

  const spaceSetSpec = { path: 'internal/config/testdata/layer-baseline.txt', format: 'set', separator: 'space', cols: 2 };
  const vSpaceBase = checkBaselineDelta('only-one-col\n', '', spaceSetSpec);
  assert.ok(vSpaceBase.some((v) => v.includes('base ') && v.includes('expected 2 whitespace-separated columns')));
  const vSpaceCur = checkBaselineDelta(
    'internal/app internal/adapters/store\n',
    ' internal/app internal/adapters/store\ninternal/app internal/adapters/store extra\n',
    spaceSetSpec,
  );
  assert.ok(vSpaceCur.some((v) => /whitespace-padded entry/u.test(v)));
  assert.ok(vSpaceCur.some((v) => /expected 2 whitespace-separated columns/u.test(v)));

  const tabSetSpec = { path: 'web/legacy-imports-baseline.txt', format: 'set', separator: 'tab', cols: 2 };
  const vTabSetBase = checkBaselineDelta('web/a.ts\tweb/b.js\textra\n', '', tabSetSpec);
  assert.ok(vTabSetBase.some((v) => v.includes('base ') && v.includes('expected 2 tab-separated columns')));
  const vTabSetCur = checkBaselineDelta(
    'web/a.ts\tweb/b.js\n',
    'web/a.ts \tweb/b.js\nweb/only-one.ts\n',
    tabSetSpec,
  );
  assert.ok(vTabSetCur.some((v) => /whitespace-padded key/u.test(v)));
  assert.ok(vTabSetCur.some((v) => /expected 2 tab-separated columns/u.test(v)));
});

test('parseCLIArgs supports --flag=value and rejects missing or conflicting arguments cleanly', () => {
  const ok1 = parseCLIArgs(['--base=origin/main', '--root=/tmp/r'], '/default');
  assert.equal(ok1.error, '');
  assert.equal(ok1.explicitBase, 'origin/main');
  assert.equal(ok1.root, resolve('/tmp/r'));

  const ok2 = parseCLIArgs(['--first-parent-from=v3.7.0'], '/default');
  assert.equal(ok2.error, '');
  assert.equal(ok2.firstParentFrom, 'v3.7.0');

  for (const args of [['--base'], ['--base='], ['--first-parent-from'], ['--first-parent-from='], ['--root'], ['--root=']]) {
    const res = parseCLIArgs(args, '/default');
    assert.match(res.error, /missing (argument|value) for --/u, `args=${JSON.stringify(args)}`);
  }

  const conflict = parseCLIArgs(['--base', 'main', '--first-parent-from', 'v3.7.0'], '/default');
  assert.match(conflict.error, /cannot combine/u);

  // CLI exits 2 with a clear message on missing argument.
  const cli = spawnSync(process.execPath, [join(REPO_ROOT, 'tools/check-baseline-monotonicity.mjs'), '--base'], { encoding: 'utf8' });
  assert.equal(cli.status, 2);
  assert.match(cli.stderr, /missing argument for --base/u);
});

test('resolveBaseCommit picks more recent merge-base when local main is stale behind origin/main', () => {
  const dir = mkdtempSync(join(tmpdir(), 'clawdline-baseline-stale-main-'));
  try {
    const git = (...args) => execFileSync('git', args, { cwd: dir, encoding: 'utf8' });
    git('init', '-b', 'main');
    git('config', 'user.email', 'test@example.com');
    git('config', 'user.name', 'Test');
    const rel = 'internal/config/testdata/struct-size-baseline.txt';
    mkdirSync(join(dir, 'internal/config/testdata'), { recursive: true });

    // c0: stale local main with ceiling 200.
    writeFileSync(join(dir, rel), 'internal/app/x\tBig\t40\t200\n');
    git('add', '.');
    git('commit', '-m', 'c0');
    const c0 = git('rev-parse', 'HEAD').trim();

    // c1: newer origin/main lowered ceiling to 150 (local main stays stale at c0).
    git('checkout', '--detach', 'HEAD');
    writeFileSync(join(dir, rel), 'internal/app/x\tBig\t40\t150\n');
    git('add', '.');
    git('commit', '-m', 'c1');
    const c1 = git('rev-parse', 'HEAD').trim();
    git('update-ref', 'refs/remotes/origin/main', c1);

    // Feature branch cut from origin/main raises ceiling from 150 to 180 (still < stale main 200!).
    git('checkout', '-b', 'feature', c1);
    writeFileSync(join(dir, rel), 'internal/app/x\tBig\t40\t180\n');
    git('add', '.');
    git('commit', '-m', 'regress above origin/main');

    const resolved = resolveBaseCommit(dir, { env: {} });
    assert.equal(resolved.error, '');
    assert.equal(resolved.base, c1, 'must pick newer origin/main merge-base over stale local main');

    const res = checkRepoBaselines(dir, { env: {} });
    assert.equal(res.status, 1);
    assert.ok(res.violations.some((v) => v.includes('from 150 to 180')));

    // Reverse: local main is ahead of origin/main; feature cut from local main picks local main.
    git('checkout', 'main');
    git('reset', '--hard', c1);
    writeFileSync(join(dir, rel), 'internal/app/x\tBig\t40\t150\ninternal/app/y\tTightened\t40\t105\n');
    git('add', '.');
    git('commit', '-m', 'card0 metric tightening on local main');
    const c2 = git('rev-parse', 'HEAD').trim();
    git('update-ref', 'refs/remotes/origin/main', c0);

    git('checkout', '-b', 'feature-from-local-main', c2);
    writeFileSync(join(dir, rel), 'internal/app/x\tBig\t40\t150\ninternal/app/y\tTightened\t40\t102\n');
    git('add', '.');
    git('commit', '-m', 'shrink on local-main branch');

    const localAhead = checkRepoBaselines(dir, { env: {} });
    assert.equal(localAhead.status, 0);
    assert.equal(localAhead.base, c2);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('first-parent-from catches earlier commit growth (510 -> 530 -> empty) and drop-then-reraise (510 -> 490 -> 505)', () => {
  const dir = mkdtempSync(join(tmpdir(), 'clawdline-baseline-first-parent-'));
  try {
    const git = (...args) => execFileSync('git', args, { cwd: dir, encoding: 'utf8' });
    git('init', '-b', 'main');
    git('config', 'user.email', 'test@example.com');
    git('config', 'user.name', 'Test');
    const rel = 'internal/config/testdata/file-size-baseline.txt';
    mkdirSync(join(dir, 'internal/config/testdata'), { recursive: true });

    // c0: 510
    writeFileSync(join(dir, rel), 'internal/app/big.go\t510\n');
    git('add', '.');
    git('commit', '-m', 'c0');
    const c0 = git('rev-parse', 'HEAD').trim();

    // c1: grew to 530
    writeFileSync(join(dir, rel), 'internal/app/big.go\t530\n');
    git('add', '.');
    git('commit', '-m', 'c1 grow');

    // c2: empty commit at tip
    git('commit', '--allow-empty', '-m', 'c2 empty');

    const grownRange = checkRepoBaselines(dir, { firstParentFrom: c0, env: { CI: 'true' } });
    assert.equal(grownRange.status, 1);
    assert.equal(grownRange.commitsChecked, 2);
    assert.ok(grownRange.violations.some((v) => v.includes('from 510 to 530')));

    // Drop then re-raise (510 -> 490 -> 505): still <= 510 end-to-end, but caught by first-parent walk!
    git('checkout', '-b', 'drop-reraise', c0);
    writeFileSync(join(dir, rel), 'internal/app/big.go\t490\n');
    git('add', '.');
    git('commit', '-m', 'shrink to 490');
    writeFileSync(join(dir, rel), 'internal/app/big.go\t505\n');
    git('add', '.');
    git('commit', '-m', 'reraise to 505');

    const reraise = checkRepoBaselines(dir, { firstParentFrom: c0, env: { CI: 'true' } });
    assert.equal(reraise.status, 1);
    assert.ok(reraise.violations.some((v) => v.includes('from 490 to 505')));

    // Strictly shrinking history passes.
    git('checkout', '-b', 'clean-shrink', c0);
    writeFileSync(join(dir, rel), 'internal/app/big.go\t500\n');
    git('add', '.');
    git('commit', '-m', 'shrink to 500');
    writeFileSync(join(dir, rel), 'internal/app/big.go\t490\n');
    git('add', '.');
    git('commit', '-m', 'shrink to 490');

    const clean = checkRepoBaselines(dir, { firstParentFrom: c0, env: { CI: 'true' } });
    assert.equal(clean.status, 0);
    assert.equal(clean.commitsChecked, 2);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('CI mode fails closed on base == HEAD or missing history, rejects leading-dash refs, and resolves previous tag', () => {
  const dir = mkdtempSync(join(tmpdir(), 'clawdline-baseline-ci-'));
  try {
    const git = (...args) => execFileSync('git', args, { cwd: dir, encoding: 'utf8' });
    git('init', '-b', 'main');
    git('config', 'user.email', 'test@example.com');
    git('config', 'user.name', 'Test');
    const rel = 'internal/config/testdata/file-size-baseline.txt';
    mkdirSync(join(dir, 'internal/config/testdata'), { recursive: true });

    // Single commit: CI with no tag and no parent fails closed with status 2.
    writeFileSync(join(dir, rel), 'internal/app/big.go\t510\n');
    git('add', '.');
    git('commit', '-m', 'initial');
    const c0 = git('rev-parse', 'HEAD').trim();

    const singleCommitCI = checkRepoBaselines(dir, { env: { CI: 'true' } });
    assert.equal(singleCommitCI.status, 2);

    // Explicit --base HEAD or GITHUB_BASE_REF resolving to HEAD fails closed in CI.
    const explicitHeadCI = checkRepoBaselines(dir, { explicitBase: 'HEAD', env: { CI: 'true' } });
    assert.equal(explicitHeadCI.status, 2);
    assert.match(explicitHeadCI.error, /base == HEAD/u);

    const ghHeadCI = checkRepoBaselines(dir, { env: { GITHUB_ACTIONS: 'true', GITHUB_BASE_REF: 'main' } });
    assert.equal(ghHeadCI.status, 2);
    assert.match(ghHeadCI.error, /base == HEAD/u);

    const fpHeadCI = checkRepoBaselines(dir, { firstParentFrom: 'HEAD', env: { CI: 'true' } });
    assert.equal(fpHeadCI.status, 2);
    assert.match(fpHeadCI.error, /base == HEAD/u);

    // Leading-dash ref rejected cleanly.
    const dashRef = checkRepoBaselines(dir, { explicitBase: '--all', env: {} });
    assert.equal(dashRef.status, 2);
    assert.match(dashRef.error, /must not start with "-"/u);

    // Tag v1.0.0 at c0, then grow at c1, then empty commit c2 -> CI auto-resolves v1.0.0 and catches growth!
    git('tag', 'v1.0.0', c0);
    writeFileSync(join(dir, rel), 'internal/app/big.go\t530\n');
    git('add', '.');
    git('commit', '-m', 'grow to 530');
    git('commit', '--allow-empty', '-m', 'empty tip');

    const ciTagRes = checkRepoBaselines(dir, { env: { GITHUB_ACTIONS: 'true' } });
    assert.equal(ciTagRes.status, 1);
    assert.equal(ciTagRes.base, c0);
    assert.ok(ciTagRes.violations.some((v) => v.includes('from 510 to 530')));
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
