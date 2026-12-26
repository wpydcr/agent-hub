// The outsider's questions go to the model through the session's own connection. A program that a session of the desktop app has
// started cannot use the app's sign-in, and nobody should have to sign in twice. claude.go puts the questions down and reads the answers.
// The desktop app folds up what a hook shows the user. So claude.go puts that down here too, and it is written into the conversation.

const every = 1000 // ms, arbitrary: an answer takes a quarter of a minute

/** @type {import('claude-code').Register} */
export const register = on => {
  on('session.start', async ($, e, next) => {
    const look = watch($)
    await look() // the first hook finds somebody here
    $.clock.every(every, look)
    return next(e)
  })
}

// The questions of a session begin with its id. Nothing is started and nothing handed over for that, so there is nothing to wait for.
function watch($) {
  const ids = new Set() // after /clear it goes on under another one, and somebody may still wait for the one before
  const asked = new Map()
  let looking = false
  return async () => {
    if (looking) return
    looking = true
    try {
      const home = (await $.env.get('AGENT_HUB_HOME')) || `${(await $.env.get('USERPROFILE')) || (await $.env.get('HOME'))}/.agent-hub`
      const dir = `${home}/asks/`
      const id = await $.session.id()
      ids.add(id)
      const files = await $.fs.list(dir).catch(() => null) // it is not there before the first mark
      const names = files?.map(f => f.name)
      for (const id of ids) if (!names?.includes(`${id}-here`)) await $.fs.write(`${dir}${id}-here`, '')
      if (!names) return
      const there = names.filter(n => n.endsWith('.ask') && [...ids].some(id => n.startsWith(`${id}-`)))
      for (const [name, stop] of asked) {
        if (there.includes(name)) continue
        stop.abort() // nobody waits for it any more, and the user would pay for the answer
        asked.delete(name)
      }
      for (const name of there) {
        if (asked.has(name)) continue
        const stop = new AbortController()
        asked.set(name, stop)
        answer($, dir + name, stop.signal).catch(err => $.ui.log(`agent-hub: ${err.message}`, { to: 'debug' }))
      }
      if ((await $.env.get('CLAUDE_CODE_ENTRYPOINT')) !== 'claude-desktop') return // a terminal shows it by itself
      for (const { name } of files.filter(f => f.size && f.name.startsWith(`${id}-`) && /\.(line|notify)$/.test(f.name)).sort((a, b) => (a.name < b.name ? -1 : 1))) {
        const line = await $.fs.read(dir + name)
        await $.fs.write(dir + name, '') // taken. Before it is shown, or one that cannot be written would come again each second
        if (name.endsWith('.line')) show($, line)
        else await $.ui.notify(line, { key: 'waits', delayMs: 5000, untilBack: true }) // not to somebody who is just coming back
      }
    } catch (err) {
      $.ui.log(`agent-hub: ${err.message}`, { to: 'debug' })
    } finally {
      looking = false
    }
  }
}

const show = ($, line) => $.ui.log(line)

async function answer($, file, signal) {
  const said = file.replace(/ask$/, 'said')
  await $.fs.write(said, '') // somebody is at it
  let r
  try {
    const { model, effort, system, material, prompt } = JSON.parse(await $.fs.read(file))
    // An older claude.go puts everything into the prompt.
    r = await $.model.complete({ model: model || (await $.session.model()), effort, ...(system ? { system, prompt: material } : { prompt }), thinking: true, maxTokens: 32000 }, { signal })
  } catch (err) {
    r = { reason: err.message }
  }
  if (!signal.aborted) await $.fs.write(said, JSON.stringify(r))
}
