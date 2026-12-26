import { expect, mock, test } from 'claude-code/testing'

// A session with its hub. The files go by their names, and the model takes twenty seconds.
async function open($, on, reply, env: Record<string, string> = { AGENT_HUB_HOME: '/hub' }) {
  const files: Record<string, string> = { '8-1.ask': question('another session'), '711-1.ask': question('one that begins alike') }
  const asked = [], logged: string[] = [], told: unknown[] = [], paths = new Set(), now = { id: '71', broken: false, stuck: '' }, name = path => path.split(/[\\/]/).pop()
  const clock = mock.clock(on)
  on('session.start', (_, e) => ({ cwd: e.cwd }))
  on('session.id', () => ({ value: now.id }))
  on('session.model', () => ({ value: 'claude-opus-5-5' }))
  on('env.get', (_, e) => ({ value: env[e.name] ?? null }))
  on('ui.log', (_, e) => (e.to === 'debug' || logged.push(e.text), { value: undefined }))
  on('ui.notify', (_, e) => (told.push(e), { value: { isSent: true, channel: 'client' } }))
  on('fs.list', () => {
    if (now.broken) throw new Error('no such folder')
    return { value: Object.keys(files).map(name => ({ name, kind: 'file', size: files[name].length, mtimeMs: 0, isLink: false })) }
  })
  on('fs.read', (_, e) => ({ value: files[name(e.path)] }))
  on('fs.write', (_, e) => {
    if (name(e.path) === now.stuck) throw new Error('in use')
    files[name(e.path)] = e.text
    paths.add(e.path.replaceAll('\\', '/').replace(/^[A-Z]:/, ''))
    return { value: undefined }
  })
  on('model.complete', async (_, e, next) => {
    asked.push(e)
    await clock.sleep(20000)
    return { value: next.signal.aborted ? { isAnswered: false, reason: 'aborted', usage: {} } : reply(e) }
  })
  const start = () => $.session.start({ cwd: '/', surface: 'desktop', isInteractive: true })
  return { files, clock, asked, logged, told, paths, now, start }
}

const question = (prompt, model = '') => JSON.stringify({ model, effort: 'low', prompt })
const says = text => ({ isAnswered: true, text, usage: { input_tokens: 1, output_tokens: 2 } })

test('several questions at once are all answered, and those of another session are left alone', async ($, on) => {
  const { files, clock, asked, start } = await open($, on, e => says(`about ${e.prompt}`))
  await start()
  files['71-1.ask'] = question('the bakery', 'claude-haiku-5-5')
  files['71-2.ask'] = question('the subtitles')
  await clock.advance(1000)
  expect(files['71-1.said']).toBe('') // taken, and whoever asked can see it
  await clock.advance(5000)
  expect(asked.map(e => [e.prompt, e.model, e.effort])).toEqual([
    ['the bakery', 'claude-haiku-5-5', 'low'],
    ['the subtitles', 'claude-opus-5-5', 'low'], // none is named, so the one that the session runs on
  ])
  await clock.advance(20000)
  expect(JSON.parse(files['71-1.said']).text).toBe('about the bakery')
  expect(JSON.parse(files['71-2.said']).text).toBe('about the subtitles')
  expect([files['8-1.said'], files['711-1.said']]).toEqual([undefined, undefined])
})

test('the instructions go beside the material, not into the message with it, and a question from an older version is asked as it is', async ($, on) => {
  const { files, clock, asked, start } = await open($, on, () => says('yes'))
  await start()
  files['71-1.ask'] = JSON.stringify({ model: '', effort: 'low', system: 'Is it done?', material: 'the fence', prompt: 'Is it done? the fence' })
  files['71-2.ask'] = question('Is it done? the gate')
  await clock.advance(30000)
  expect(asked.map(e => [e.system, e.prompt])).toEqual([
    ['Is it done?', 'the fence'],
    [undefined, 'Is it done? the gate'],
  ])
})

test('a question that is taken back is stopped and gets no answer', async ($, on) => {
  const { files, clock, start } = await open($, on, () => says('too late'))
  await start()
  files['71-1.ask'] = question('the move')
  await clock.advance(3000)
  delete files['71-1.ask']
  await clock.advance(30000)
  expect(files['71-1.said']).toBe('')
})

test('why there is no answer gets back as well', async ($, on) => {
  const { files, clock, start } = await open($, on, () => ({ isAnswered: false, reason: 'api-error', status: 429, error: 'rate_limit', usage: {} }))
  await start()
  files['71-1.ask'] = question('the orchard')
  await clock.advance(30000)
  expect(JSON.parse(files['71-1.said']).error).toBe('rate_limit')
})

test('it can be seen from the first moment on that somebody is here, and no program is started for it', async ($, on) => {
  const { files, now, clock, start } = await open($, on, e => says(`about ${e.prompt}`))
  now.broken = true // nobody has asked on this computer before
  await start()
  expect(files['71-here']).toBe('')
  now.broken = false
  delete files['71-here'] // swept away as an old one
  files['71-1.ask'] = question('the harvest')
  await clock.advance(30000)
  expect([files['71-here'], JSON.parse(files['71-1.said']).text]).toEqual(['', 'about the harvest'])
})

test('a question that stood there before the session came is taken, and one that is under way outlives a folder that cannot be read', async ($, on) => {
  const { files, now, clock, start } = await open($, on, () => says('still wanted'))
  files['71-1.ask'] = question('the choir')
  await start()
  await clock.advance(5000)
  now.broken = true
  await clock.advance(5000)
  now.broken = false
  await clock.advance(20000)
  expect(JSON.parse(files['71-1.said']).text).toBe('still wanted')
})

test('after /clear both the new conversation and what was asked for the old one are looked after', async ($, on) => {
  const { files, now, clock, start } = await open($, on, e => says(`about ${e.prompt}`))
  await start()
  files['71-1.ask'] = question('the recipe')
  await clock.advance(3000)
  now.id = '72'
  await clock.advance(2000)
  expect(files['72-here']).toBe('')
  files['72-1.ask'] = question('the tax form')
  await clock.advance(30000)
  expect([files['71-1.said'], files['72-1.said']].map(t => JSON.parse(t).text)).toEqual(['about the recipe', 'about the tax form'])
})

for (const [where, env, dir] of [
  ['on Windows', { USERPROFILE: '/users/ann', HOME: '/other' }, '/users/ann/.agent-hub'],
  ['elsewhere', { HOME: '/users/ann' }, '/users/ann/.agent-hub'],
  ['with a folder of its own', { AGENT_HUB_HOME: '/hub', USERPROFILE: '/users/ann', HOME: '/users/ann' }, '/hub'],
] as const) {
  test(`it looks where the program puts the questions (${where})`, async ($, on) => {
    const { paths, start } = await open($, on, () => says('?'), env)
    await start()
    expect([...paths]).toEqual([`${dir}/asks/71-here`])
  })
}

const desktop = { AGENT_HUB_HOME: '/hub', CLAUDE_CODE_ENTRYPOINT: 'claude-desktop' }

test('what the user has to hear is written into the conversation once, in its order, and only that of this session', async ($, on) => {
  const { files, now, clock, logged, start } = await open($, on, () => says('?'), desktop)
  await start()
  await clock.advance(3000)
  expect(logged).toEqual([])
  files['71-200-1.line'] = 'The caterer is still missing.'
  files['71-100-9.line'] = 'I plan the harvest supper. It is over when the list is there.'
  files['8-100-1.line'] = 'From another session.'
  files['711-100-1.line'] = 'From one that begins alike.'
  await clock.advance(5000)
  expect(logged).toEqual(['I plan the harvest supper. It is over when the list is there.', 'The caterer is still missing.'])
  expect(Object.keys(files).filter(n => n.endsWith('.line') && files[n])).toEqual(['8-100-1.line', '711-100-1.line'])
  now.id = '72' // after /clear
  files['71-300-1.line'] = 'About what was cleared away.'
  files['72-300-1.line'] = 'I book a van.'
  await clock.advance(2000)
  expect(logged.slice(2)).toEqual(['I book a van.'])
})

test('that a session waits for the user is raised as a notification, once, and not written into the conversation', async ($, on) => {
  const { files, clock, logged, told, start } = await open($, on, () => says('?'), desktop)
  await start()
  files['71-100-1.notify'] = 'May I book the van?'
  files['8-100-1.notify'] = 'From another session.'
  files['71-200-1.line'] = 'The caterer is still missing.'
  await clock.advance(5000)
  expect(told).toEqual([expect.objectContaining({ text: 'May I book the van?', untilBack: true })])
  expect(logged).toEqual(['The caterer is still missing.'])
})

test('a notification waits five seconds, for whoever is just coming back', async ($, on) => {
  const { files, clock, told, start } = await open($, on, () => says('?'), desktop)
  await start()
  files['71-100-1.notify'] = 'May I book the van?'
  await clock.advance(2000)
  expect(told).toEqual([expect.objectContaining({ delayMs: 5000 })])
})

test('a later notification takes the place of the one before, so there is never more than one', async ($, on) => {
  const { files, clock, told, start } = await open($, on, () => says('?'), desktop)
  await start()
  files['71-100-1.notify'] = 'May I book the van?'
  await clock.advance(2000)
  files['71-200-1.notify'] = 'Which hall do you want?'
  await clock.advance(2000)
  expect(told).toEqual(['May I book the van?', 'Which hall do you want?'].map(text => expect.objectContaining({ text, key: 'waits' })))
})

for (const by of ['cli', 'claude-vscode', 'sdk-cli', null]) {
  test(`only the desktop app hides what a hook shows, so nothing is said twice elsewhere (${by})`, async ($, on) => {
    const { files, clock, logged, told, start } = await open($, on, () => says('?'), { AGENT_HUB_HOME: '/hub', ...(by && { CLAUDE_CODE_ENTRYPOINT: by }) })
    await start()
    files['71-100-1.line'] = 'The van is booked.'
    files['71-100-2.notify'] = 'May I pay for the van?' // there it would ring at once, whoever sits in front of it
    await clock.advance(3000)
    expect([logged, told]).toEqual([[], []])
  })
}

test('a line that cannot be marked as taken is not shown again and again, and the questions go on', async ($, on) => {
  const { files, now, clock, logged, start } = await open($, on, () => says('two boats'), desktop)
  now.stuck = '71-100-1.line'
  await start()
  files['71-100-1.line'] = 'The van is booked.'
  files['71-1.ask'] = question('the boats')
  await clock.advance(30000)
  expect(logged).toEqual([])
  expect(JSON.parse(files['71-1.said']).text).toBe('two boats')
})
