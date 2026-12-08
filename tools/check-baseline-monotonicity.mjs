#!/usr/bin/env node
// tools/check-baseline-monotonicity.mjs [--base <ref>] [--root <dir>]
//
// Enforces that existing code-shape and debt ceiling baseline files only
// shrink relative to the merge-base commit: no new entries may be added and
// no numeric ceiling may be raised.
//
// Base resolution order:
//   1. Explicit --base <ref> or CLAWDLINE_BASELINE_BASE (uses merge-base HEAD <ref>)
//   2. GITHUB_BASE_REF in CI (origin/<ref>, falling back to <ref>)
//   3. Local merge-base HEAD main (matching tools/check-plan.mjs)
//   4. Fallback merge-base HEAD origin/main, then HEAD
//
// Exit: 0 clean, 1 baseline grew or malformed, 2 could not determine base/git state.
import { spawnSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';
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
  { path: 'web/file-size-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] },
  { path: 'web/function-size-baseline.txt', format: 'tab', keyCols: 2, numCols: [2, 3] },
  { path: 'web/legacy-imports-baseline.txt', format: 'set', separator: 'tab' },
  { path: 'web/raw-event-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] },
  { path: 'web/timer-workaround-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] },
  // check-effects.mjs permits --tighten to add newly created console files only
  // when they introduce zero setInterval calls (col 2) and zero async effects (col 3).
  // Existing files may never grow any of the three counts.
  { path: 'web/effect-baseline.txt', format: 'tab', keyCols: 1, numCols: [1, 2, 3], allowNewIfZeroCols: [2, 3] },
];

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
      nums.push(Number.parseInt(cell, 10));
    }
    if (badNum) continue;
    entries.set(key, nums);
  }
  return { entries, errors };
}

export function checkBaselineDelta(baseText, currentText, spec) {
  const base = parseBaseline(baseText, spec);
  const current = parseBaseline(currentText, spec);
  const violations = [...current.errors];
  for (const [key, curNums] of current.entries) {
    if (!base.entries.has(key)) {
      if (spec.allowNewIfZeroCols && spec.allowNewIfZeroCols.length > 0) {
        const zeroOK = spec.allowNewIfZeroCols.every((colIdx) => {
          const numPos = spec.numCols.indexOf(colIdx);
          return numPos >= 0 && curNums[numPos] === 0;
        });
        if (zeroOK) continue;
      }
      violations.push(`${spec.path}: added new baseline entry "${key}" (baselines may only shrink; remove the violation instead of expanding the baseline)`);
      continue;
    }
    const baseNums = base.entries.get(key);
    const numCols = spec.numCols ?? [];
    for (let i = 0; i < numCols.length; i++) {
      if (curNums[i] > baseNums[i]) {
        violations.push(`${spec.path}: raised ceiling for "${key}" (column ${numCols[i] + 1}) from ${baseNums[i]} to ${curNums[i]} (baselines may only shrink)`);
      }
    }
  }
  return violations;
}

function runGit(root, args) {
  return spawnSync('git', args, { cwd: root, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
}

export function resolveBaseCommit(root, { explicitBase = '', env = process.env, git = runGit } = {}) {
  const tryMergeBase = (ref) => {
    const r = git(root, ['merge-base', 'HEAD', ref]);
    if (r.status === 0 && r.stdout.trim()) return r.stdout.trim();
    return '';
  };
  const explicit = explicitBase || env.CLAWDLINE_BASELINE_BASE || '';
  if (explicit) {
    const mb = tryMergeBase(explicit);
    if (!mb) return { base: '', error: `could not resolve merge-base between HEAD and "${explicit}"` };
    return { base: mb, error: '' };
  }
  if (env.GITHUB_BASE_REF) {
    const mb = tryMergeBase(`origin/${env.GITHUB_BASE_REF}`) || tryMergeBase(env.GITHUB_BASE_REF);
    if (mb) return { base: mb, error: '' };
  }
  for (const ref of ['main', 'origin/main', 'HEAD']) {
    const mb = tryMergeBase(ref);
    if (mb) return { base: mb, error: '' };
  }
  return { base: '', error: 'could not resolve git base commit for baseline monotonicity check' };
}

function readGitBlob(root, base, relPath, git) {
  const check = git(root, ['cat-file', '-e', `${base}:${relPath}`]);
  if (check.status !== 0) {
    // Distinguish missing path from broken git repository.
    const headOK = git(root, ['rev-parse', '--verify', `${base}^{commit}`]);
    if (headOK.status !== 0) {
      return { exists: false, text: '', error: `base commit "${base}" is not readable` };
    }
    return { exists: false, text: '', error: '' };
  }
  const show = git(root, ['show', `${base}:${relPath}`]);
  if (show.status !== 0) {
    return { exists: false, text: '', error: `git show ${base}:${relPath} failed: ${show.stderr.trim()}` };
  }
  return { exists: true, text: show.stdout, error: '' };
}

export function checkRepoBaselines(root, { explicitBase = '', env = process.env, git = runGit, baselines = BASELINES } = {}) {
  const { base, error } = resolveBaseCommit(root, { explicitBase, env, git });
  if (error) return { status: 2, base: '', checked: 0, violations: [], error };
  const violations = [];
  let checked = 0;
  for (const spec of baselines) {
    const blob = readGitBlob(root, base, spec.path, git);
    if (blob.error) return { status: 2, base, checked, violations, error: blob.error };
    if (!blob.exists) continue; // Brand-new baseline file introduced by a new guard.
    checked++;
    const fullPath = join(root, spec.path);
    if (!existsSync(fullPath)) continue; // Entire debt baseline retired.
    const currentText = readFileSync(fullPath, 'utf8');
    violations.push(...checkBaselineDelta(blob.text, currentText, spec));
  }
  return { status: violations.length > 0 ? 1 : 0, base, checked, violations, error: '' };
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
  console.log(`baseline monotonicity: ${result.checked} file(s) clean against ${result.base.slice(0, 9)}`);
}
