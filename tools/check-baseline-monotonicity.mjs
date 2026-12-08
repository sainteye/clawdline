#!/usr/bin/env node
// tools/check-baseline-monotonicity.mjs [--base <ref> | --first-parent-from <ref>] [--root <dir>]
//
// Enforces that existing code-shape and debt ceiling baseline files only
// shrink relative to the merge-base commit (or across every consecutive
// first-parent commit in --first-parent-from <ref>..HEAD): no new entries may
// be added and no numeric ceiling may be raised. Checks BOTH the git index
// (staged snapshot) and the working tree, rejects symlinks (including ancestor
// directory symlinks) and deleted registered baseline files, and uses BigInt
// for exact ceiling comparisons.
//
// Base resolution order:
//   1. Explicit --base <ref> or CLAWDLINE_BASELINE_BASE (merge-base --all HEAD <ref>)
//   2. GITHUB_BASE_REF in CI (origin/<ref>, falling back to <ref>; fails with exit 2 if unresolvable or == HEAD)
//   3. Local merge-base against main & origin/main:
//      - On a non-main branch when both resolve, picks the more recent merge-base
//        (git merge-base --is-ancestor) so a stale local main never weakens the ratchet.
//      - Directly on local main outside CI, compares against HEAD with an explicit notice.
//   4. In CI when on main or neither main/origin/main resolves, resolves the previous
//      tag (git describe --tags --abbrev=0 HEAD^) or HEAD~1, and fails closed (exit 2)
//      if base == HEAD or history is missing.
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
  { path: 'internal/config/testdata/layer-baseline.txt', format: 'set', separator: 'space', cols: 2 },
  { path: 'internal/config/testdata/package-file-count-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] },
  { path: 'internal/config/testdata/reexport-alias-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] },
  { path: 'internal/config/testdata/struct-size-baseline.txt', format: 'tab', keyCols: 2, numCols: [2, 3] },
  { path: 'web/console/mirror-test-baseline.json', format: 'json-mirror' },
  { path: 'web/file-size-baseline.txt', format: 'tab', keyCols: 1, numCols: [1] },
  { path: 'web/function-size-baseline.txt', format: 'tab', keyCols: 2, numCols: [2, 3] },
  { path: 'web/legacy-imports-baseline.txt', format: 'set', separator: 'tab', cols: 2 },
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
      const wantCols = spec.cols ?? 2;
      let parts;
      if (spec.separator === 'space') {
        if (raw !== raw.trim()) {
          errors.push(`${spec.path}:${lineNo}: empty or whitespace-padded entry "${raw}"`);
          continue;
        }
        parts = raw.split(/\s+/u);
        if (parts.length !== wantCols || parts.some((p) => p === '')) {
          errors.push(`${spec.path}:${lineNo}: expected ${wantCols} whitespace-separated columns, got ${parts.length}: ${raw}`);
          continue;
        }
      } else {
        parts = raw.split('\t');
        if (parts.length !== wantCols) {
          errors.push(`${spec.path}:${lineNo}: expected ${wantCols} tab-separated columns, got ${parts.length}: ${raw}`);
          continue;
        }
        if (parts.some((p) => p === '' || p !== p.trim())) {
          errors.push(`${spec.path}:${lineNo}: empty or whitespace-padded key in "${raw}"`);
          continue;
        }
      }
      const key = parts.join(spec.separator === 'space' ? ' ' : '\t');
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
  if (base.errors.length > 0) {
    violations.push(...base.errors.map((e) => `${prefix}base ${e}`));
    return violations;
  }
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

function isCIEnv(env = process.env) {
  return env.CI === 'true' || env.CI === '1' || env.GITHUB_ACTIONS === 'true';
}

function isInvalidRef(ref) {
  return !ref || ref.startsWith('-');
}

function makeGitHelpers(root, git) {
  const tryMergeBase = (ref) => {
    if (isInvalidRef(ref)) return { base: '', ambiguous: false, found: false, invalidRef: true };
    const verify = git(root, ['rev-parse', '--verify', '--end-of-options', `${ref}^{commit}`]);
    if (verify.status !== 0) return { base: '', ambiguous: false, found: false, invalidRef: false };
    const r = git(root, ['merge-base', '--all', '--end-of-options', 'HEAD', ref]);
    if (r.status !== 0) return { base: '', ambiguous: false, found: false, invalidRef: false };
    const bases = r.stdout.trim().split(/\r?\n/u).filter(Boolean);
    if (bases.length > 1) {
      return { base: '', ambiguous: true, found: true, invalidRef: false };
    }
    return { base: bases[0] ?? '', ambiguous: false, found: Boolean(bases[0]), invalidRef: false };
  };

  const isAncestor = (ancestor, descendant) => {
    const r = git(root, ['merge-base', '--is-ancestor', '--end-of-options', ancestor, descendant]);
    return r.status === 0;
  };

  const tryCITagOrParent = (head) => {
    const desc = git(root, ['describe', '--tags', '--abbrev=0', 'HEAD^']);
    if (desc.status === 0 && desc.stdout.trim()) {
      const tag = desc.stdout.trim();
      if (!isInvalidRef(tag)) {
        const tagCommit = git(root, ['rev-parse', '--verify', '--end-of-options', `${tag}^{commit}`]);
        if (tagCommit.status === 0 && tagCommit.stdout.trim() && tagCommit.stdout.trim() !== head) {
          return { base: tagCommit.stdout.trim(), head, error: '' };
        }
      }
    }
    const parent = git(root, ['rev-parse', '--verify', 'HEAD~1^{commit}']);
    if (parent.status === 0 && parent.stdout.trim() && parent.stdout.trim() !== head) {
      return { base: parent.stdout.trim(), head, error: '' };
    }
    return { base: '', head, error: 'CI checkout has no distinct base ref, previous tag, or parent commit (shallow clone?)' };
  };

  return { tryMergeBase, isAncestor, tryCITagOrParent };
}

export function resolveBaseCommit(root, { explicitBase = '', env = process.env, git = runGit } = {}) {
  const headRes = git(root, ['rev-parse', '--verify', 'HEAD^{commit}']);
  if (headRes.status !== 0 || !headRes.stdout.trim()) {
    return { base: '', head: '', error: 'could not resolve HEAD commit' };
  }
  const head = headRes.stdout.trim();
  const isCI = isCIEnv(env);
  const { tryMergeBase, isAncestor, tryCITagOrParent } = makeGitHelpers(root, git);

  const explicit = explicitBase || env.CLAWDLINE_BASELINE_BASE || '';
  if (explicit) {
    if (isInvalidRef(explicit)) {
      return { base: '', head, error: `invalid base ref "${explicit}" (must not start with "-")` };
    }
    const res = tryMergeBase(explicit);
    if (res.ambiguous) return { base: '', head, error: `multiple merge-bases between HEAD and "${explicit}"; pass an exact commit with --base` };
    if (!res.found) return { base: '', head, error: `could not resolve merge-base between HEAD and "${explicit}"` };
    if (isCI && res.base === head) {
      return { base: '', head, error: `CI checkout resolved base == HEAD for "${explicit}" (nothing to compare)` };
    }
    return { base: res.base, head, error: '' };
  }
  if (env.GITHUB_BASE_REF) {
    if (isInvalidRef(env.GITHUB_BASE_REF)) {
      return { base: '', head, error: `invalid GITHUB_BASE_REF "${env.GITHUB_BASE_REF}"` };
    }
    for (const ref of [`origin/${env.GITHUB_BASE_REF}`, env.GITHUB_BASE_REF]) {
      const res = tryMergeBase(ref);
      if (res.ambiguous) return { base: '', head, error: `multiple merge-bases for GITHUB_BASE_REF "${ref}"` };
      if (res.found) {
        if (isCI && res.base === head) {
          return { base: '', head, error: `CI checkout resolved base == HEAD for GITHUB_BASE_REF "${ref}" (nothing to compare)` };
        }
        return { base: res.base, head, error: '' };
      }
    }
    return { base: '', head, error: `GITHUB_BASE_REF="${env.GITHUB_BASE_REF}" could not be resolved (shallow clone? fetch base branch history)` };
  }

  const mainRes = tryMergeBase('main');
  if (mainRes.ambiguous) return { base: '', head, error: 'multiple merge-bases between HEAD and "main"; pass --base <commit>' };
  const originRes = tryMergeBase('origin/main');
  if (originRes.ambiguous) return { base: '', head, error: 'multiple merge-bases between HEAD and "origin/main"; pass --base <commit>' };

  if (mainRes.found && originRes.found) {
    if (!isCI && mainRes.base === head) {
      return { base: head, head, error: '' };
    }
    let chosen;
    if (mainRes.base === originRes.base) {
      chosen = mainRes.base;
    } else if (isAncestor(mainRes.base, originRes.base)) {
      // Local main is stale behind origin/main; prefer the newer origin/main merge-base.
      chosen = originRes.base;
    } else if (isAncestor(originRes.base, mainRes.base)) {
      // Local main is ahead of origin/main (e.g. feature branch cut from local main).
      chosen = mainRes.base;
    } else {
      return { base: '', head, error: 'merge-bases for main and origin/main are incomparable; pass --base <commit>' };
    }
    if (isCI && chosen === head) {
      return tryCITagOrParent(head);
    }
    return { base: chosen, head, error: '' };
  }

  if (mainRes.found || originRes.found) {
    const chosen = mainRes.found ? mainRes.base : originRes.base;
    if (isCI && chosen === head) {
      return tryCITagOrParent(head);
    }
    return { base: chosen, head, error: '' };
  }

  if (isCI) {
    return tryCITagOrParent(head);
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

function hasSymlinkSegment(root, relPath) {
  const parts = relPath.split('/');
  let cur = root;
  for (let i = 0; i < parts.length; i++) {
    cur = join(cur, parts[i]);
    let st;
    try {
      st = lstatSync(cur);
    } catch {
      return { exists: false, isSymlink: false, isFile: false };
    }
    if (st.isSymbolicLink()) {
      return { exists: true, isSymlink: true, isFile: false };
    }
    if (i === parts.length - 1) {
      return { exists: true, isSymlink: false, isFile: st.isFile() };
    }
  }
  return { exists: false, isSymlink: false, isFile: false };
}

function checkIndexAndWorktreeAgainst(root, refCommit, baselines, git, violations, checkedFiles) {
  for (const spec of baselines) {
    const baseBlob = readGitTreeEntry(root, refCommit, spec.path, git);
    if (baseBlob.error) return baseBlob.error;
    if (!baseBlob.exists) continue; // Brand-new baseline file introduced by a new guard.
    checkedFiles.add(spec.path);

    // 1. Check git index (staged snapshot) so staged growth cannot hide behind a reverted worktree.
    const idx = readIndexEntry(root, spec.path, git);
    if (idx.error) return idx.error;
    if (!idx.exists) {
      violations.push(`[index] ${spec.path}: registered baseline file was deleted from the index (keep an empty/header-only file instead of deleting it)`);
    } else if (idx.mode !== '100644' && idx.mode !== '100755') {
      violations.push(`[index] ${spec.path}: registered baseline must be a regular file, got git mode ${idx.mode}`);
    } else {
      violations.push(...checkBaselineDelta(baseBlob.text, idx.text, spec, 'index'));
    }

    // 2. Check working tree (must exist as a regular file, with no symlinks in its path).
    const pathState = hasSymlinkSegment(root, spec.path);
    if (!pathState.exists) {
      violations.push(`[worktree] ${spec.path}: registered baseline file is missing (keep an empty/header-only file instead of deleting it)`);
      continue;
    }
    if (pathState.isSymlink || !pathState.isFile) {
      violations.push(`[worktree] ${spec.path}: registered baseline must be a regular file, not a symlink or directory`);
      continue;
    }
    const workText = readFileSync(join(root, spec.path), 'utf8');
    if (!idx.exists || workText !== idx.text) {
      violations.push(...checkBaselineDelta(baseBlob.text, workText, spec, 'worktree'));
    }
  }
  return '';
}

export function checkRepoBaselines(root, { explicitBase = '', firstParentFrom = '', env = process.env, git = runGit, baselines = BASELINES } = {}) {
  if (explicitBase && firstParentFrom) {
    return { status: 2, base: '', head: '', checked: 0, commitsChecked: 0, violations: [], error: 'cannot combine --base and --first-parent-from' };
  }
  if (firstParentFrom) {
    const resolved = resolveBaseCommit(root, { explicitBase: firstParentFrom, env, git });
    if (resolved.error) {
      return { status: 2, base: '', head: '', checked: 0, commitsChecked: 0, violations: [], error: resolved.error };
    }
    const { base, head } = resolved;
    const revList = git(root, ['rev-list', '--first-parent', '--reverse', '--end-of-options', `${base}..${head}`]);
    if (revList.status !== 0) {
      return { status: 2, base, head, checked: 0, commitsChecked: 0, violations: [], error: `git rev-list --first-parent ${base}..${head} failed: ${revList.stderr.trim()}` };
    }
    const commits = revList.stdout.trim().split(/\r?\n/u).filter(Boolean);
    const violations = [];
    const checkedFiles = new Set();
    let prev = base;
    for (const cur of commits) {
      const label = `${prev.slice(0, 9)}..${cur.slice(0, 9)}`;
      for (const spec of baselines) {
        const baseBlob = readGitTreeEntry(root, prev, spec.path, git);
        if (baseBlob.error) return { status: 2, base, head, checked: checkedFiles.size, commitsChecked: commits.length, violations, error: baseBlob.error };
        if (!baseBlob.exists) continue;
        checkedFiles.add(spec.path);
        const curBlob = readGitTreeEntry(root, cur, spec.path, git);
        if (curBlob.error) return { status: 2, base, head, checked: checkedFiles.size, commitsChecked: commits.length, violations, error: curBlob.error };
        if (!curBlob.exists) {
          violations.push(`[${label}] ${spec.path}: registered baseline file was deleted (keep an empty/header-only file instead of deleting it)`);
          continue;
        }
        if (curBlob.mode !== '100644' && curBlob.mode !== '100755') {
          violations.push(`[${label}] ${spec.path}: registered baseline must be a regular file, got git mode ${curBlob.mode}`);
          continue;
        }
        if (curBlob.text !== baseBlob.text) {
          violations.push(...checkBaselineDelta(baseBlob.text, curBlob.text, spec, label));
        }
      }
      prev = cur;
    }
    const wtErr = checkIndexAndWorktreeAgainst(root, head, baselines, git, violations, checkedFiles);
    if (wtErr) {
      return { status: 2, base, head, checked: checkedFiles.size, commitsChecked: commits.length, violations, error: wtErr };
    }
    return { status: violations.length > 0 ? 1 : 0, base, head, checked: checkedFiles.size, commitsChecked: commits.length, violations, error: '' };
  }

  const { base, head, error } = resolveBaseCommit(root, { explicitBase, env, git });
  if (error) return { status: 2, base: '', head: '', checked: 0, commitsChecked: 0, violations: [], error };
  const violations = [];
  const checkedFiles = new Set();
  const wtErr = checkIndexAndWorktreeAgainst(root, base, baselines, git, violations, checkedFiles);
  if (wtErr) {
    return { status: 2, base, head, checked: checkedFiles.size, commitsChecked: 0, violations, error: wtErr };
  }
  return { status: violations.length > 0 ? 1 : 0, base, head, checked: checkedFiles.size, commitsChecked: 0, violations, error: '' };
}

export function parseCLIArgs(argv, defaultRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..')) {
  let explicitBase = '';
  let firstParentFrom = '';
  let root = defaultRoot;
  let help = false;
  const readValue = (flag, inline, i) => {
    if (inline !== undefined) {
      if (!inline) return { value: '', nextIndex: i, error: `missing value for ${flag}` };
      return { value: inline, nextIndex: i, error: '' };
    }
    if (i + 1 >= argv.length || argv[i + 1] === '') {
      return { value: '', nextIndex: i, error: `missing argument for ${flag}` };
    }
    return { value: argv[i + 1], nextIndex: i + 1, error: '' };
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') {
      help = true;
      continue;
    }
    if (arg === '--base' || arg.startsWith('--base=')) {
      const inline = arg.startsWith('--base=') ? arg.slice('--base='.length) : undefined;
      const r = readValue('--base', inline, i);
      if (r.error) return { explicitBase, firstParentFrom, root, help, error: r.error };
      explicitBase = r.value;
      i = r.nextIndex;
    } else if (arg === '--first-parent-from' || arg.startsWith('--first-parent-from=')) {
      const inline = arg.startsWith('--first-parent-from=') ? arg.slice('--first-parent-from='.length) : undefined;
      const r = readValue('--first-parent-from', inline, i);
      if (r.error) return { explicitBase, firstParentFrom, root, help, error: r.error };
      firstParentFrom = r.value;
      i = r.nextIndex;
    } else if (arg === '--root' || arg.startsWith('--root=')) {
      const inline = arg.startsWith('--root=') ? arg.slice('--root='.length) : undefined;
      const r = readValue('--root', inline, i);
      if (r.error) return { explicitBase, firstParentFrom, root, help, error: r.error };
      root = resolve(r.value);
      i = r.nextIndex;
    } else {
      return { explicitBase, firstParentFrom, root, help, error: `unknown argument: ${arg}` };
    }
  }
  if (explicitBase && firstParentFrom) {
    return { explicitBase, firstParentFrom, root, help, error: 'cannot combine --base and --first-parent-from' };
  }
  return { explicitBase, firstParentFrom, root, help, error: '' };
}

function parseCLI(argv) {
  const parsed = parseCLIArgs(argv);
  if (parsed.help) {
    console.log('Usage: node tools/check-baseline-monotonicity.mjs [--base <ref> | --first-parent-from <ref>] [--root <dir>]');
    process.exit(0);
  }
  if (parsed.error) {
    console.error(`check-baseline-monotonicity: ${parsed.error}`);
    process.exit(2);
  }
  return parsed;
}

if (process.argv[1] && resolve(process.argv[1]) === resolve(fileURLToPath(import.meta.url))) {
  const { explicitBase, firstParentFrom, root } = parseCLI(process.argv.slice(2));
  const result = checkRepoBaselines(root, { explicitBase, firstParentFrom });
  if (result.status === 2) {
    console.error(`baseline monotonicity: error: ${result.error}`);
    process.exit(2);
  }
  if (result.status === 1) {
    console.error(`baseline monotonicity: ${result.violations.length} violation(s) against ${result.base.slice(0, 9)}:`);
    for (const v of result.violations) console.error(`  ${v}`);
    process.exit(1);
  }
  if (firstParentFrom) {
    const suffix = result.base === result.head ? ' (base == HEAD; uncommitted & staged changes only)' : '';
    console.log(`baseline monotonicity: ${result.checked} file(s) clean across ${result.commitsChecked} first-parent commit(s) from ${result.base.slice(0, 9)}${suffix}`);
  } else {
    const suffix = result.base === result.head ? ' (base == HEAD; uncommitted & staged changes only — pass --base origin/main to check committed history)' : '';
    console.log(`baseline monotonicity: ${result.checked} file(s) clean against ${result.base.slice(0, 9)}${suffix}`);
  }
}
