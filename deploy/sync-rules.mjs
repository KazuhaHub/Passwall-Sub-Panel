#!/usr/bin/env node
// Takes the official rules from the rules repository into this one.
//
//   node deploy/sync-rules.mjs           take the latest release
//   node deploy/sync-rules.mjs --check   say whether a newer release is out
//
// WHY THE RULES ARE COMMITTED RATHER THAN FETCHED BY THE BUILD. The panel
// embeds its default rule set (go:embed). A build that downloaded it would need
// the network, would give two different binaries for one commit, and would
// leave no record of which rules a release shipped. So a release of the rules
// is taken deliberately, by this script, and lands as an ordinary reviewed
// change: the file exactly as published, and internal/seed/rules.lock.json
// naming it. A test in internal/seed holds the two together, which is also
// what stops the rules being edited here by hand; they are changed in the
// rules repository.
//
// A release is trusted as far as HTTPS to GitHub and the SHA-256 in its index
// go. There is no signature and no key to keep.
//
// Exit status: 0 done, or current; 1 (--check only) a newer release is out;
// 2 the release could not be read or does not hold together. "Could not tell"
// is never 0.

import { createHash } from 'node:crypto'
import { readFileSync, renameSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const REPOSITORY = 'KazuhaHub/Passwall-Rules'
const FORMAT = 1
const MAX_BYTES = 8 << 20
const root = fileURLToPath(new URL('..', import.meta.url))

class Unusable extends Error {}

function options(argv) {
  const opt = {
    check: false,
    from: `https://raw.githubusercontent.com/${REPOSITORY}/release`,
    rules: join(root, 'internal/seed/files/rulesets/default-rules.yaml'),
    lock: join(root, 'internal/seed/rules.lock.json'),
    withdrawn: join(root, 'internal/seed/official_rules_withdrawn.txt'),
  }
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === '--check') opt.check = true
    else if (['--from', '--rules', '--lock', '--withdrawn'].includes(argv[i]) && argv[i + 1]) opt[argv[i].slice(2)] = argv[++i]
    else throw new Unusable(`unknown argument ${argv[i]}`)
  }
  return opt
}

// `from` is the release branch over HTTPS, or a directory holding the same
// tree (a checkout of that branch; the tests).
async function read(from, path) {
  if (!/^https:\/\//.test(from)) {
    try {
      return readFileSync(join(from, path))
    } catch (err) {
      throw new Unusable(`cannot read ${path}: ${err.message}`)
    }
  }
  let response
  try {
    response = await fetch(`${from}/${path}`, { redirect: 'error', signal: AbortSignal.timeout(30_000) })
  } catch (err) {
    throw new Unusable(`cannot fetch ${path}: ${err.message}`)
  }
  if (!response.ok) throw new Unusable(`cannot fetch ${path}: HTTP ${response.status}`)
  const body = Buffer.from(await response.arrayBuffer())
  if (body.length > MAX_BYTES) throw new Unusable(`${path} is ${body.length} bytes`)
  return body
}

async function latest(from) {
  let index
  try {
    index = JSON.parse((await read(from, 'v1/index.json')).toString('utf8'))
  } catch (err) {
    if (err instanceof Unusable) throw err
    throw new Unusable(`the index is not JSON: ${err.message}`)
  }
  if (index?.format !== FORMAT) throw new Unusable(`the index has format ${index?.format}, this script reads ${FORMAT}`)
  if (!Number.isInteger(index.serial) || index.serial < 1) throw new Unusable(`the index has serial ${index.serial}`)
  // The archive copy is immutable; default-rules.yaml beside the index moves.
  if (index.file !== `archive/default-rules-${index.serial}.yaml`) throw new Unusable(`the index names ${index.file}`)
  if (!/^[0-9a-f]{64}$/.test(index.sha256 ?? '')) throw new Unusable('the index has no SHA-256')
  const body = await read(from, `v1/${index.file}`)
  if (body.length !== index.size) throw new Unusable(`${index.file} is ${body.length} bytes, the index says ${index.size}`)
  const sum = createHash('sha256').update(body).digest('hex')
  if (sum !== index.sha256) throw new Unusable(`${index.file} hashes to ${sum}, the index says ${index.sha256}`)
  // The file says which release it is, and the panel acts on that number.
  const stamp = /^official:\n(?:  .*\n)*?  serial: (\d+)\n/m.exec(body.toString('utf8'))
  if (!stamp || Number(stamp[1]) !== index.serial) {
    throw new Unusable(`${index.file} carries serial ${stamp?.[1] ?? 'none'}, the index says ${index.serial}`)
  }
  return { index, body }
}

function locked(path) {
  let raw
  try {
    raw = readFileSync(path, 'utf8')
  } catch (err) {
    if (err.code === 'ENOENT') return null
    throw new Unusable(`cannot read ${path}: ${err.message}`)
  }
  const lock = JSON.parse(raw)
  if (!Number.isInteger(lock.serial)) throw new Unusable(`${path} has no serial`)
  return lock
}

// The rules of a release file, as written: the list items of its `content`.
function ruleValues(text) {
  const out = new Set()
  let inside = false
  for (const line of String(text).split(/\r?\n/)) {
    if (/^content:/.test(line)) inside = true
    else if (inside && /^\S/.test(line)) inside = false
    else if (inside) {
      const m = /^\s+- (.+)$/.exec(line)
      if (m) out.add(m[1].trim())
    }
  }
  return out
}

// Records the rules the release being taken drops (see the header of the
// file). Lines are only ever added.
function recordWithdrawn(path, bodies) {
  // Everything any of the bodies had and the last one lacks.
  const now = ruleValues(bodies[bodies.length - 1])
  const dropped = [...new Set(bodies.slice(0, -1).flatMap(body => [...ruleValues(body)]))].filter(rule => !now.has(rule))
  if (dropped.length === 0) return 0
  let header = []
  const listed = new Set()
  try {
    for (const line of readFileSync(path, 'utf8').split('\n')) {
      if (line.startsWith('#')) header.push(line)
      else if (line.trim() !== '') listed.add(line.trim())
    }
  } catch (err) {
    if (err.code !== 'ENOENT') throw new Unusable(`cannot read ${path}: ${err.message}`)
  }
  const added = dropped.filter(rule => !listed.has(rule))
  for (const rule of added) listed.add(rule)
  writeFileSync(path + '.tmp', [...header, ...[...listed].sort()].join('\n') + '\n')
  renameSync(path + '.tmp', path)
  return added.length
}

async function main() {
  const opt = options(process.argv.slice(2))
  const lock = locked(opt.lock)
  const { index, body } = await latest(opt.from)
  if (lock && index.serial < lock.serial) {
    throw new Unusable(`the latest release is ${index.serial}, older than the ${lock.serial} taken here`)
  }
  if (lock && index.serial === lock.serial) {
    if (index.sha256 !== lock.sha256) throw new Unusable(`release ${index.serial} changed after it was taken here`)
    // The lock can be right while the rules beside it were edited by hand.
    let held = null
    try {
      held = createHash('sha256').update(readFileSync(opt.rules)).digest('hex')
    } catch {}
    if (held === lock.sha256) {
      console.log(`rules ${lock.serial} are current`)
      return 0
    }
    if (opt.check) throw new Unusable(`the rules here are not release ${lock.serial} as published`)
    writeFileSync(opt.rules + '.tmp', body)
    renameSync(opt.rules + '.tmp', opt.rules)
    console.log(`restored rules ${lock.serial} as published`)
    return 0
  }
  if (opt.check) {
    console.log(`rules ${index.serial} are out, ${lock ? lock.serial : 'none'} taken here: run node deploy/sync-rules.mjs`)
    return 1
  }
  const next = { repository: REPOSITORY, serial: index.serial, file: index.file, sha256: index.sha256, released_at: index.released_at }
  // What this release drops is recorded first: a run that stops after it has
  // listed a line too early, which is harmless, never one too few.
  const bodies = []
  try {
    bodies.push(readFileSync(opt.rules, 'utf8'))
  } catch {}
  // The releases this run skips over: a rule that came and went among them
  // is in neither file here. Archive copies never change or disappear.
  for (let serial = (lock ? lock.serial : index.serial) + 1; serial < index.serial; serial++) {
    const between = await read(opt.from, `v1/archive/default-rules-${serial}.yaml`)
    const stamp = /^official:\n(?:  .*\n)*?  serial: (\d+)\n/m.exec(between.toString('utf8'))
    if (!stamp || Number(stamp[1]) !== serial) throw new Unusable(`archive/default-rules-${serial}.yaml carries serial ${stamp?.[1] ?? 'none'}`)
    bodies.push(between)
  }
  const withdrawn = recordWithdrawn(opt.withdrawn, [...bodies, body])
  // Both through a rename, the lock last: a lock never names rules that are
  // not there.
  writeFileSync(opt.rules + '.tmp', body)
  renameSync(opt.rules + '.tmp', opt.rules)
  writeFileSync(opt.lock + '.tmp', JSON.stringify(next, null, 2) + '\n')
  renameSync(opt.lock + '.tmp', opt.lock)
  console.log(`took rules ${index.serial} (${lock ? `from ${lock.serial}` : 'first'}), sha256 ${index.sha256}; ${withdrawn} dropped rule lines recorded`)
  return 0
}

main().then(
  code => { process.exitCode = code },
  err => {
    console.error(`sync-rules: ${err.message}`)
    process.exitCode = 2
  },
)
