#!/usr/bin/env node
// tools/check-baseline-monotonicity.mjs [--base <ref>] [--root <dir>]
//
// Enforces that existing code-shape and debt ceiling baseline files only
// shrink relative to the merge-base commit: no new entries may be added and
// no numeric ceiling may be raised. Checks BOTH the git index (staged
// snapshot) and the working tree, rejects symlinks and deleted registered
// baseline files, and uses BigInt for exact ceiling comparisons.
//
// Base resolution order:
//   1. Explicit --base <ref> or CLAWDLINE_BASELINE_BASE (merge-base --all HEAD <ref>)
//   2. GITHUB_BASE_REF in CI (origin/<ref>, falling back to <ref>; fails with exit 2 if unresolvable)
//   3. Local merge-base HEAD main (matching tools/check-plan.mjs), then origin/main
//   4. HEAD fallback ONLY outside CI (printed explicitly as base == HEAD; CI exits 2)
//
// Exit: 0 clean, 1 baseline grew or malformed, 2 could not determine base/git state.
import { spawnSync } from 'node:child_process';
import { lstatSync, readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

export const BASELINES = [
  { path: 'internal/config/testdata/file-size-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] },
  { path: 'internal/config/testdata/forwarding-shell-baseline.txt', format: 'tab', keyCols: 2, numCols: [2] },
  { path: 'internal/config/testdata/function-size-baseline.txt', format: 'tab', keyCols: 2, numCols: [2, 3] },
  { path: 'internal/config/testdata/layer-baseline.txt', format: 'set', separator: 'space' },
  { path: 'internal/config/testdata/package-file-count-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] },
  { path: 'internal/config/testdata/reexport-alias-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] },
  { path: 'internal/config/testdata/struct-size-baseline.txt', format: 'tab', keyCols: 2, numCols: [2, 3] },
  { path: 'web/console/mirror-test-baseline.json', format: 'json-mirror' },
  { path: 'web/file-size-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] },
  { path: 'web/function-size-baseline.txt', format: 'tab', keyCols: 2, numCols: [2, 3] },
  { path: 'web/legacy-imports-baseline.txt', format: 'set', separator: 'tab' },
  { path: 'web/raw-event-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] },
  { path: 'web/timer-workaround-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] },
  // check-effects.mjs permits --tighten to add newly created console files only
  // when they introduce zero setInterval calls (col 2) and zero async effects (col 3);
  // unlisted files are also permitted plain sync effects by check-effects.mjs.
  // Existing files may never grow any of the three counts.
  { path: 'web/effect-baseline.txt', format: 'tab', keyCols: 1, numCols: [1, 2, 3], allowNewIfZeroCols: [2, 3] },
];

function isPlainObject(v) {
  return v !== null && typeof v === 'object' && !Array.isArray(v);
}

function isNonNegativeSafeInt(v) {
  return typeof v === 'number' && Number.isInteger(v) && Number.isSafeInteger(v) && v >= 0;
}

export function parseMirrorBaseline(text, filePath) {
  let obj;
  try {
    obj = JSON.parse(text);
  } catch (err) {
    return { total: 0n, files: new Map(), errors: [`${filePath}: invalid JSON: ${err.message}`] };
  }
  const errors = [];
  if (!isPlainObject(obj)) {
    return { total: 0n, files: new Map(), errors: [`${filePath}: root must be a JSON object`] };
  }
  if (!isNonNegativeSafeInt(obj.total)) {
    errors.push(`${filePath}: "total" must be a non-negative integer`);
  }
  if (!isPlainObject(obj.files)) {
    errors.push(`${filePath}: "files" must be a JSON object`);
    return { total: BigInt(isNonNegativeSafeInt(obj.total) ? obj.total : 0), files: new Map(), errors };
  }
  const files = new Map();
  for (const [rel, entry] of Object.entries(obj.files)) {
    if (!isPlainObject(entry)) {
      errors.push(`${filePath}: entry for "${rel}" must be a JSON object`);
      continue;
    }
    if (!isNonNegativeSafeInt(entry.count)) {
      errors.push(`${filePath}: entry "${rel}" has non-integer count`);
      continue;
    }
    if (!isPlainObject(entry.patterns)) {
      errors.push(`${filePath}: entry "${rel}" must have a "patterns" object`);
      continue;
    }
    const patterns = new Map();
    for (const [pat, cnt] of Object.entries(entry.patterns)) {
      if (!isNonNegativeSafeInt(cnt)) {
        errors.push(`${filePath}: entry "${rel}" pattern count must be a non-negative integer`);
        continue;
      }
      patterns.set(pat, BigInt(cnt));
    }
    files.set(rel, { count: BigInt(entry.count), patterns });
  }
  return { total: BigInt(isNonNegativeSafeInt(obj.total) ? obj.total : 0), files, errors };
}

export function parseBaseline(text, spec) {
  const entries = new Map();
  const errors = [];
  const lines = text.split(/\r?\n/u);
  for (let i = 0; i < lines.length; i++) {
    const raw = lines[i];
    if (raw.startsWith('#') || raw.trim() === '') continue;
    const lineNo = i + 1;
    if (spec.format === 'set') {
      const key = spec.separator === 'space'
        ? raw.trim().split(/\s+/u).join(' ')
        : raw.split('\t').map((s) => s.trim()).join('\t');
      if (entries.has(key)) {
        errors.push(`${spec.path}:${lineNo}: duplicate baseline entry "${key}"`);
        continue;
      }
      entries.set(key, []);
      continue;
    }
    const cols = raw.split('\t');
    const wantCols = Math.max(spec.keyCols, ...spec.numCols.map((c) => c + 1));
    if (cols.length !== wantCols) {
      errors.push(`${spec.path}:${lineNo}: expected ${wantCols} tab-separated columns, got ${cols.length}: ${raw}`);
      continue;
    }
    const keyParts = cols.slice(0, spec.keyCols);
    if (keyParts.some((k) => k === '' || k !== k.trim())) {
      errors.push(`${spec.path}:${lineNo}: empty or whitespace-padded key in "${raw}"`);
      continue;
    }
    const key = keyParts.join('\t');
    if (entries.has(key)) {
      errors.push(`${spec.path}:${lineNo}: duplicate baseline key "${key}"`);
      continue;
    }
    const nums = [];
    let badNum = false;
    for (const colIdx of spec.numCols) {
      const cell = cols[colIdx];
      if (!/^\d+$/u.test(cell)) {
        errors.push(`${spec.path}:${lineNo}: non-integer ceiling "${cell}" for "${key}"`);
        badNum = true;
        break;
      }
      nums.push(BigInt(cell));
    }
    if (badNum) continue;
    entries.set(key, nums);
  }
  return { entries, errors };
}

export function checkBaselineDelta(baseText, currentText, spec, snapshotLabel = '') {
  const prefix = snapshotLabel ? `[${snapshotLabel}] ` : '';
  if (spec.format === 'json-mirror') {
    const base = parseMirrorBaseline(baseText, spec.path);
    const current = parseMirrorBaseline(currentText, spec.path);
    const violations = current.errors.map((e) => `${prefix}${e}`);
    if (base.errors.length > 0) {
      violations.push(...base.errors.map((e) => `${prefix}base ${e}`));
      return violations;
    }
    if (current.total > base.total) {
      violations.push(`${prefix}${spec.path}: raised total from ${base.total} to ${current.total} (baselines may only shrink)`);
    }
    for (const [rel, curFile] of current.files) {
      const baseFile = base.files.get(rel);
      if (!baseFile) {
        if (curFile.count > 0n || curFile.patterns.size > 0) {
          violations.push(`${prefix}${spec.path}: added new baseline file "${rel}" (baselines may only shrink)`);
        }
        continue;
      }
      if (curFile.count > baseFile.count) {
        violations.push(`${prefix}${spec.path}: raised count for "${rel}" from ${baseFile.count} to ${curFile.count}`);
      }
      for (const [pat, curCnt] of curFile.patterns) {
        if (curCnt === 0n) continue;
        const baseCnt = baseFile.patterns.get(pat) ?? 0n;
        if (!baseFile.patterns.has(pat)) {
          violations.push(`${prefix}${spec.path}: added new pattern for "${rel}" (${pat.slice(0, 80)})`);
        } else if (curCnt > baseCnt) {
          violations.push(`${prefix}${spec.path}: raised pattern count for "${rel}" from ${baseCnt} to ${curCnt}`);
        }
      }
    }
    return violations;
  }

  const base = parseBaseline(baseText, spec);
  const current = parseBaseline(currentText, spec);
  const violations = current.errors.map((e) => `${prefix}${e}`);
  const numCols = spec.numCols ?? [];
  for (const [key, curNums] of current.entries) {
    if (!base.entries.has(key)) {
      if (spec.allowNewIfZeroCols && spec.allowNewIfZeroCols.length > 0) {
        const zeroOK = spec.allowNewIfZeroCols.every((colIdx) => {
          const numPos = numCols.indexOf(colIdx);
          return numPos >= 0 && curNums[numPos] === 0n;
        });
        if (zeroOK) continue;
      }
      violations.push(`${prefix}${spec.path}: added new baseline entry "${key}" (baselines may only shrink; remove the violation instead of expanding the baseline)`);
      continue;
    }
    const baseNums = base.entries.get(key);
    for (let i = 0; i < numCols.length; i++) {
      if (curNums[i] > baseNums[i]) {
        violations.push(`${prefix}${spec.path}: raised ceiling for "${key}" (column ${numCols[i] + 1}) from ${baseNums[i]} to ${curNums[i]} (baselines may only shrink)`);
      }
    }
  }
  return violations;
}

function runGit(root, args) {
  return spawnSync('git', args, { cwd: root, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
}

export function resolveBaseCommit(root, { explicitBase = '', env = process.env, git = runGit } = {}) {
  const headRes = git(root, ['rev-parse', '--verify', 'HEAD^{commit}']);
  if (headRes.status !== 0 || !headRes.stdout.trim()) {
    return { base: '', head: '', error: 'could not resolve HEAD commit' };
  }
  const head = headRes.stdout.trim();
  const isCI = env.CI === 'true' || env.CI === '1' || env.GITHUB_ACTIONS === 'true';

  const tryMergeBase = (ref) => {
    const verify = git(root, ['rev-parse', '--verify', `${ref}^{commit}`]);
    if (verify.status !== 0) return { base: '', ambiguous: false, found: false };
    const r = git(root, ['merge-base', '--all', 'HEAD', ref]);
    if (r.status !== 0) return { base: '', ambiguous: false, found: false };
    const bases = r.stdout.trim().split(/\r?\n/u).filter(Boolean);
    if (bases.length > 1) {
      return { base: '', ambiguous: true, found: true };
    }
    return { base: bases[0] ?? '', ambiguous: false, found: Boolean(bases[0]) };
  };

  const explicit = explicitBase || env.CLAWDLINE_BASELINE_BASE || '';
  if (explicit) {
    const res = tryMergeBase(explicit);
    if (res.ambiguous) return { base: '', head, error: `multiple merge-bases between HEAD and "${explicit}"; pass an exact commit with --base` };
    if (!res.found) return { base: '', head, error: `could not resolve merge-base between HEAD and "${explicit}"` };
    return { base: res.base, head, error: '' };
  }
  if (env.GITHUB_BASE_REF) {
    for (const ref of [`origin/${env.GITHUB_BASE_REF}`, env.GITHUB_BASE_REF]) {
      const res = tryMergeBase(ref);
      if (res.ambiguous) return { base: '', head, error: `multiple merge-bases for GITHUB_BASE_REF "${ref}"` };
      if (res.found) return { base: res.base, head, error: '' };
    }
    return { base: '', head, error: `GITHUB_BASE_REF="${env.GITHUB_BASE_REF}" could not be resolved (shallow clone? fetch base branch history)` };
  }
  for (const ref of ['main', 'origin/main']) {
    const res = tryMergeBase(ref);
    if (res.ambiguous) return { base: '', head, error: `multiple merge-bases between HEAD and "${ref}"; pass --base <commit>` };
    if (res.found) {
      if (isCI && res.base === head) {
        // On a CI run directly on main/origin/main, try parent commit HEAD~1 if available.
        const parent = git(root, ['rev-parse', '--verify', 'HEAD~1^{commit}']);
        if (parent.status === 0 && parent.stdout.trim()) {
          return { base: parent.stdout.trim(), head, error: '' };
        }
        return { base: '', head, error: 'CI checkout has no distinct base ref or parent commit (shallow clone?)' };
      }
      return { base: res.base, head, error: '' };
    }
  }
  if (isCI) {
    const parent = git(root, ['rev-parse', '--verify', 'HEAD~1^{commit}']);
    if (parent.status === 0 && parent.stdout.trim()) {
      return { base: parent.stdout.trim(), head, error: '' };
    }
    return { base: '', head, error: 'CI checkout could not resolve main, origin/main, or HEAD~1 (shallow clone?)' };
  }
  return { base: head, head, error: '' };
}

function readGitTreeEntry(root, base, relPath, git) {
  const ls = git(root, ['ls-tree', '-z', base, '--', relPath]);
  if (ls.status !== 0) {
    return { exists: false, mode: '', text: '', error: `git ls-tree ${base} ${relPath} failed: ${ls.stderr.trim()}` };
  }
  const entry = ls.stdout.split('\0').filter(Boolean)[0] ?? '';
  if (!entry) return { exists: false, mode: '', text: '', error: '' };
  const mode = entry.split(' ')[0];
  if (mode !== '100644' && mode !== '100755') {
    return { exists: true, mode, text: '', error: `base ${relPath} is not a regular file (git mode ${mode})` };
  }
  const show = git(root, ['show', `${base}:${relPath}`]);
  if (show.status !== 0) {
    return { exists: true, mode, text: '', error: `git show ${base}:${relPath} failed: ${show.stderr.trim()}` };
  }
  return { exists: true, mode, text: show.stdout, error: '' };
}

function readIndexEntry(root, relPath, git) {
  const ls = git(root, ['ls-files', '--stage', '-z', '--', relPath]);
  if (ls.status !== 0) {
    return { exists: false, mode: '', text: '', error: `git ls-files --stage ${relPath} failed: ${ls.stderr.trim()}` };
  }
  const entry = ls.stdout.split('\0').filter(Boolean)[0] ?? '';
  if (!entry) return { exists: false, mode: '', text: '', error: '' };
  const mode = entry.split(' ')[0];
  if (mode !== '100644' && mode !== '100755') {
    return { exists: true, mode, text: '', error: '' }; // Reported as violation by caller.
  }
  const show = git(root, ['show', `:${relPath}`]);
  if (show.status !== 0) {
    return { exists: true, mode, text: '', error: `git show :${relPath} failed: ${show.stderr.trim()}` };
  }
  return { exists: true, mode, text: show.stdout, error: '' };
}

export function checkRepoBaselines(root, { explicitBase = '', env = process.env, git = runGit, baselines = BASELINES } = {}) {
  const { base, head, error } = resolveBaseCommit(root, { explicitBase, env, git });
  if (error) return { status: 2, base: '', head: '', checked: 0, violations: [], error };
  const violations = [];
  let checked = 0;
  for (const spec of baselines) {
    const baseBlob = readGitTreeEntry(root, base, spec.path, git);
    if (baseBlob.error) return { status: 2, base, head, checked, violations, error: baseBlob.error };
    if (!baseBlob.exists) continue; // Brand-new baseline file introduced by a new guard.
    checked++;

    // 1. Check git index (staged snapshot) so staged growth cannot hide behind a reverted worktree.
    const idx = readIndexEntry(root, spec.path, git);
    if (idx.error) return { status: 2, base, head, checked, violations, error: idx.error };
    if (!idx.exists) {
      violations.push(`[index] ${spec.path}: registered baseline file was deleted from the index (keep an empty/header-only file instead of deleting it)`);
    } else if (idx.mode !== '100644' && idx.mode !== '100755') {
      violations.push(`[index] ${spec.path}: registered baseline must be a regular file, got git mode ${idx.mode}`);
    } else {
      violations.push(...checkBaselineDelta(baseBlob.text, idx.text, spec, 'index'));
    }

    // 2. Check working tree (must exist as a regular file, never a symlink).
    const fullPath = join(root, spec.path);
    let st;
    try {
      st = lstatSync(fullPath);
    } catch {
      violations.push(`[worktree] ${spec.path}: registered baseline file is missing (keep an empty/header-only file instead of deleting it)`);
      continue;
    }
    if (st.isSymbolicLink() || !st.isFile()) {
      violations.push(`[worktree] ${spec.path}: registered baseline must be a regular file, not a symlink or directory`);
      continue;
    }
    const workText = readFileSync(fullPath, 'utf8');
    if (!idx.exists || workText !== idx.text) {
      violations.push(...checkBaselineDelta(baseBlob.text, workText, spec, 'worktree'));
    }
  }
  return { status: violations.length > 0 ? 1 : 0, base, head, checked, violations, error: '' };
}

function parseCLI(argv) {
  let explicitBase = '';
  let root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === '--base' && argv[i + 1]) {
      explicitBase = argv[++i];
    } else if (argv[i] === '--root' && argv[i + 1]) {
      root = resolve(argv[++i]);
    } else if (argv[i] === '--help' || argv[i] === '-h') {
      console.log('Usage: node tools/check-baseline-monotonicity.mjs [--base <ref>] [--root <dir>]');
      process.exit(0);
    } else {
      console.error(`check-baseline-monotonicity: unknown argument: ${argv[i]}`);
      process.exit(2);
    }
  }
  return { explicitBase, root };
}

if (process.argv[1] && resolve(process.argv[1]) === resolve(fileURLToPath(import.meta.url))) {
  const { explicitBase, root } = parseCLI(process.argv.slice(2));
  const result = checkRepoBaselines(root, { explicitBase });
  if (result.status === 2) {
    console.error(`baseline monotonicity: error: ${result.error}`);
    process.exit(2);
  }
  if (result.status === 1) {
    console.error(`baseline monotonicity: ${result.violations.length} violation(s) against ${result.base.slice(0, 9)}:`);
    for (const v of result.violations) console.error(`  ${v}`);
    process.exit(1);
  }
  const suffix = result.base === result.head ? ' (base == HEAD; uncommitted & staged changes only)' : '';
  console.log(`baseline monotonicity: ${result.checked} file(s) clean against ${result.base.slice(0, 9)}${suffix}`);
}
