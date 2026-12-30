import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { test } from 'node:test'

// The official rules are maintained in the rules repository and embedded here
// as published. sync-rules.mjs is the only way they get in: it takes a release,
// checks it against the release's own index, and writes the file and the lock
// together. These tests drive it against a release kept in a local directory;
// no test touches the network.

const script = fileURLToPath(new URL('./sync-rules.mjs', import.meta.url))
const sha256 = body => createHash('sha256').update(body).digest('hex')

function release(dir, serial, body, change = {}) {
  mkdirSync(join(dir, 'v1', 'archive'), { recursive: true })
  const file = `archive/default-rules-${serial}.yaml`
  writeFileSync(join(dir, 'v1', file), body)
  const index = { format: 1, serial, released_at: '2026-01-01T00:00:00Z', file, size: Buffer.byteLength(body), sha256: sha256(body), ...change }
  writeFileSync(join(dir, 'v1', 'index.json'), JSON.stringify(index))
}

function workspace(t) {
  const dir = mkdtempSync(join(tmpdir(), 'psp-sync-rules-'))
  t.after(() => rmSync(dir, { recursive: true, force: true })) // only this test's mkdtemp
  const rules = join(dir, 'default-rules.yaml')
  const lock = join(dir, 'rules.lock.json')
  const from = join(dir, 'release')
  const withdrawn = join(dir, 'withdrawn.txt')
  const run = (...args) => spawnSync(process.execPath, [script, '--from', from, '--rules', rules, '--lock', lock, '--withdrawn', withdrawn, ...args], { encoding: 'utf8', timeout: 20_000 })
  return { from, rules, lock, withdrawn, run }
}

const body = serial => `official:\n  serial: ${serial}\ncontent: |\n  - MATCH,DIRECT\n`

test('takes a release: the file as published, and a lock that names it', t => {
  const w = workspace(t)
  release(w.from, 7, body(7))
  const result = w.run()
  assert.equal(result.status, 0, result.stderr)
  assert.equal(readFileSync(w.rules, 'utf8'), body(7))
  const lock = JSON.parse(readFileSync(w.lock, 'utf8'))
  assert.deepEqual(lock, {
    repository: 'KazuhaHub/Passwall-Rules', serial: 7, file: 'archive/default-rules-7.yaml',
    sha256: sha256(body(7)), released_at: '2026-01-01T00:00:00Z',
  })
  assert.equal(w.run('--check').status, 0, 'the release just taken is current')
})

test('--check says when a newer release is out, and changes nothing', t => {
  const w = workspace(t)
  release(w.from, 7, body(7))
  assert.equal(w.run().status, 0)
  release(w.from, 8, body(8))
  const result = w.run('--check')
  assert.equal(result.status, 1, result.stderr)
  assert.match(result.stdout, /\b8\b/)
  assert.equal(readFileSync(w.rules, 'utf8'), body(7))
  assert.equal(JSON.parse(readFileSync(w.lock, 'utf8')).serial, 7)
})

for (const [name, change, replace] of [
  ['a file that is not the one the index names', { sha256: 'a'.repeat(64) }],
  ['a file of another size', { size: 1 }],
  ['an index of a format this script does not know', { format: 2 }],
  ['a file name that leaves the release', { file: '../../outside.yaml' }],
  ['a release whose file carries another serial', {}, body(6)],
]) {
  test(`refuses ${name}, and writes nothing`, t => {
    const w = workspace(t)
    release(w.from, 7, body(7))
    assert.equal(w.run().status, 0)
    release(w.from, 8, body(8), change)
    if (replace) writeFileSync(join(w.from, 'v1', 'archive', 'default-rules-8.yaml'), replace)
    if (replace) writeFileSync(join(w.from, 'v1', 'index.json'), JSON.stringify({ format: 1, serial: 8, released_at: 'x', file: 'archive/default-rules-8.yaml', size: Buffer.byteLength(replace), sha256: sha256(replace) }))
    for (const args of [[], ['--check']]) {
      const result = w.run(...args)
      assert.equal(result.status, 2, `${args}: status=${result.status} ${result.stdout}${result.stderr}`)
    }
    assert.equal(readFileSync(w.rules, 'utf8'), body(7))
    assert.equal(JSON.parse(readFileSync(w.lock, 'utf8')).serial, 7)
  })
}

test('never goes back to an older release', t => {
  const w = workspace(t)
  release(w.from, 7, body(7))
  assert.equal(w.run().status, 0)
  release(w.from, 6, body(6))
  assert.equal(w.run().status, 2)
  assert.equal(w.run('--check').status, 2)
  assert.equal(readFileSync(w.rules, 'utf8'), body(7))
})

test('a release that cannot be read is "could not tell", not "current"', t => {
  const w = workspace(t)
  release(w.from, 7, body(7))
  assert.equal(w.run().status, 0)
  rmSync(join(w.from, 'v1', 'index.json'))
  assert.equal(w.run('--check').status, 2)
})

test('a release that changed after it was taken is refused', t => {
  const w = workspace(t)
  release(w.from, 7, body(7))
  assert.equal(w.run().status, 0)
  release(w.from, 7, body(7) + '  # later\n')
  assert.equal(w.run().status, 2)
  assert.equal(w.run('--check').status, 2)
  assert.equal(readFileSync(w.rules, 'utf8'), body(7))
})

test('--check with nothing taken yet reports the release, and writes nothing', t => {
  const w = workspace(t)
  release(w.from, 7, body(7))
  assert.equal(w.run('--check').status, 1)
  assert.throws(() => readFileSync(w.lock))
})

test('rules edited by hand are not "current": --check says so, a run restores them', t => {
  const w = workspace(t)
  release(w.from, 7, body(7))
  assert.equal(w.run().status, 0)
  writeFileSync(w.rules, body(7) + '  - DOMAIN,example.com,DIRECT\n')
  assert.equal(w.run('--check').status, 2)
  assert.equal(w.run().status, 0)
  assert.equal(readFileSync(w.rules, 'utf8'), body(7))
})

// Putting official rules back over edited ones must tell an old official line
// from one of the administrator's own, so every line a release drops is
// recorded when the release is taken.
test('taking a release records the rule lines it drops', t => {
  const w = workspace(t)
  const rules = (serial, lines) => `official:\n  serial: ${serial}\ncontent: |\n  # note\n${lines.map(l => `  - ${l}\n`).join('')}`
  release(w.from, 3, rules(3, ['DOMAIN,a.example,X', 'DOMAIN,b.example,X', 'MATCH,DIRECT']))
  assert.equal(w.run().status, 0)
  writeFileSync(w.withdrawn, '# header\nDOMAIN,old.example,X\n')
  release(w.from, 4, rules(4, ['DOMAIN,a.example,Y', 'DOMAIN,c.example,X', 'MATCH,DIRECT']))
  const out = w.run()
  assert.equal(out.status, 0, out.stderr)
  assert.equal(readFileSync(w.withdrawn, 'utf8'), '# header\nDOMAIN,a.example,X\nDOMAIN,b.example,X\nDOMAIN,old.example,X\n')
  // A line that comes back stays listed: nothing is ever taken out.
  release(w.from, 5, rules(5, ['DOMAIN,old.example,X', 'MATCH,DIRECT']))
  assert.equal(w.run().status, 0)
  assert.equal(readFileSync(w.withdrawn, 'utf8'), '# header\nDOMAIN,a.example,X\nDOMAIN,a.example,Y\nDOMAIN,b.example,X\nDOMAIN,c.example,X\nDOMAIN,old.example,X\n')
})

// A build can skip releases. A rule that came and went between two builds is
// in neither embedded file, so the releases in between are read as well.
test('records what the releases in between dropped', t => {
  const w = workspace(t)
  const rules = (serial, lines) => `official:\n  serial: ${serial}\ncontent: |\n${lines.map(l => `  - ${l}\n`).join('')}`
  release(w.from, 3, rules(3, ['DOMAIN,a.example,X', 'MATCH,DIRECT']))
  assert.equal(w.run().status, 0)
  release(w.from, 4, rules(4, ['DOMAIN,a.example,X', 'DOMAIN,brief.example,X', 'MATCH,DIRECT']))
  release(w.from, 5, rules(5, ['DOMAIN,a.example,X', 'MATCH,DIRECT']))
  const out = w.run()
  assert.equal(out.status, 0, out.stderr)
  assert.equal(readFileSync(w.withdrawn, 'utf8'), 'DOMAIN,brief.example,X\n')
})

test('a release in between that cannot be read stops the run before anything is written', t => {
  const w = workspace(t)
  release(w.from, 3, body(3))
  assert.equal(w.run().status, 0)
  release(w.from, 5, body(5))
  const out = w.run()
  assert.equal(out.status, 2)
  assert.match(out.stderr, /default-rules-4\.yaml/)
  assert.match(readFileSync(w.rules, 'utf8'), /serial: 3/)
})
