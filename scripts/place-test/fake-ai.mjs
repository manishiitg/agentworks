// A tiny OpenAI-compatible endpoint, so the app test needs no AI account. It answers every message with the same words,
// and when a message says "write the file NAME" it first asks for the tool that does it.
import http from 'node:http'

export const MODEL = 'place-test'
export const REPLY = 'The test reply arrived.'

const textOf = content => typeof content === 'string' ? content : (content || []).map(part => part.text || '').join('')

/** The tool call that writes a file, with whichever tool this CLI offers. */
function writeCall(tools, name) {
  const has = wanted => tools.find(tool => tool.function?.name === wanted)
  const text = 'Written by the agent.\n'
  if (has('write')) return { name: 'write', arguments: { path: name, content: text } }
  if (has('bash')) return { name: 'bash', arguments: { command: `echo 'Written by the agent.' > '${name}'` } }
  return undefined
}

export function startFakeAI(log = () => {}) {
  const server = http.createServer((req, res) => {
    let raw = ''
    req.on('data', chunk => { raw += chunk })
    req.on('end', () => {
      if (req.method === 'GET') {
        res.setHeader('content-type', 'application/json')
        res.end(JSON.stringify({ object: 'list', data: [{ id: MODEL, object: 'model' }] }))
        return
      }
      let body = {}
      try { body = JSON.parse(raw) } catch { /* answered below like any other message */ }
      const messages = body.messages || []
      const lastUser = messages.findLastIndex(message => message.role === 'user')
      const file = textOf(messages[lastUser]?.content).match(/write the file ([\w./-]+)/i)?.[1]
      const acted = messages.slice(lastUser + 1).some(message => message.role === 'tool')
      const call = file && !acted ? writeCall(body.tools || [], file) : undefined
      log(`[fake-ai] ${req.url} messages=${messages.length} tools=${(body.tools || []).map(tool => tool.function?.name).join(',')} file=${file || ''} call=${call?.name || ''}`)
      const id = `chatcmpl-${Date.now()}`
      const toolCalls = call && [{ index: 0, id: `call_${Date.now()}`, type: 'function', function: { name: call.name, arguments: JSON.stringify(call.arguments) } }]
      const message = toolCalls ? { role: 'assistant', content: null, tool_calls: toolCalls } : { role: 'assistant', content: REPLY }
      const finish = toolCalls ? 'tool_calls' : 'stop'
      const usage = { prompt_tokens: 10, completion_tokens: 5, total_tokens: 15 }
      const base = { id, created: Math.floor(Date.now() / 1000), model: MODEL }
      if (!body.stream) {
        res.setHeader('content-type', 'application/json')
        res.end(JSON.stringify({ ...base, object: 'chat.completion', choices: [{ index: 0, message, finish_reason: finish }], usage }))
        return
      }
      res.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' })
      const send = data => res.write(`data: ${JSON.stringify({ ...base, object: 'chat.completion.chunk', ...data })}\n\n`)
      send({ choices: [{ index: 0, delta: message, finish_reason: null }] })
      send({ choices: [{ index: 0, delta: {}, finish_reason: finish }], usage })
      res.end('data: [DONE]\n\n')
    })
  })
  // The throwaway company server's Pi template points here before this process starts.
  const port = process.env.GITHUB_ACTIONS === 'true' ? 18092 : 0
  return new Promise(resolve => server.listen(port, '127.0.0.1', () => resolve({ server, port: server.address().port })))
}
