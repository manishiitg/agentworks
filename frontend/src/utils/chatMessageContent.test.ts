import { expect, it } from 'vitest'
import { skillMessageLabel, attachmentDisplayName, composerTextFromSentMessage, getDisplaySafeUserMessageContent, getUserMessageAttachmentPaths } from './chatMessageContent'

// PLAT-746: native async answers leaked their transport envelope into the chat.
it('shows selected and typed answers without changing the native reply payload', () => {
  const raw = '<send_user_message_question_reply>\n' + JSON.stringify([{ questionItemId: 'internal-id', question: 'Which chat?', answer: 'The code chat' }, { answer: 'Option A, my note' }]) + '\n</send_user_message_question_reply>'
  expect(getDisplaySafeUserMessageContent(raw)).toBe('The code chat\n\nOption A, my note')
  // PLAT-746-899: the server's carry-on note after the block is for the agent, not shown as the person's words.
  expect(getDisplaySafeUserMessageContent(raw + '\n\nCarry on with the task.')).toBe('The code chat\n\nOption A, my note')
  const malformed = '<send_user_message_question_reply>not json</send_user_message_question_reply>'
  expect(getDisplaySafeUserMessageContent(malformed)).toBe(malformed)
  expect(getDisplaySafeUserMessageContent('ordinary answer')).toBe('ordinary answer')
})

// PLAT-746-938: native transport trims leading blank lines on image-only sends.
it('renders caption-less attachment context as files, not a raw path bubble', () => {
  const path = 'Crew/example/uploads/image.png'
  for (const prefix of ['', '\n\n', '  \n']) {
    const content = `${prefix}📁 Files in context: ${path}`
    expect(getUserMessageAttachmentPaths(content)).toEqual([path])
    expect(getDisplaySafeUserMessageContent(content)).toBe('')
  }
  const captioned = `Read this\n\n📁 Files in context: ${path}`
  expect(getUserMessageAttachmentPaths(captioned)).toEqual([path])
  expect(getDisplaySafeUserMessageContent(captioned)).toBe('Read this')
  const prose = `Please explain 📁 Files in context: ${path}`
  expect(getUserMessageAttachmentPaths(prose)).toEqual([])
  expect(getDisplaySafeUserMessageContent(prose)).toBe(prose)
})

// A PDF chip showed its upload id ("0ca67187-99fe-…") instead of the name the person gave the file.
it('names an attached file by its own name, not its upload id', () => {
  expect(attachmentDisplayName('uploads/0ca67187-99fe-4ebd-98fd-9f09f7022e3d-Report 2026.pdf')).toBe('Report 2026.pdf')
  expect(attachmentDisplayName('docs/plan-v2.md')).toBe('plan-v2.md')
})

// Owner, 22 Nov: a fork's first-turn note showed as the person's own message.
it('keeps a first-turn fork, copy or helper note out of the person\'s message', () => {
  const note = '[This chat is a fork. It is "B", a separate agent forked from "A". The parent\'s job was: review tools]'
  expect(getDisplaySafeUserMessageContent(note + '\n\ngo')).toBe('go')
  expect(getDisplaySafeUserMessageContent('[This chat is "Helper", a helper agent opened by "A".]\n\nCheck the list')).toBe('Check the list')
  // Owner, 24 Nov: a fork whose parent had no purpose saved its note without the closing bracket.
  const unclosed = '[This chat is a fork. It is "B", a separate agent forked from "A". To reach it, send through AgentBridge; send only a hand-off, a blocker or a result.'
  expect(getDisplaySafeUserMessageContent(unclosed + '\n\ncan you create a skill')).toBe('can you create a skill')
  expect(getDisplaySafeUserMessageContent('[This chat is my note] but\n\nnot a first-turn note')).toBe('[This chat is my note] but\n\nnot a first-turn note')
})

// Owner, 26 Nov: the chat's reply style and card note is for the agent, never shown as the person's words.
it('hides the chat settings note from the person message', () => {
  expect(getDisplaySafeUserMessageContent('Which next?\n\n⚙️ Chat settings: Reply concisely: lead with the result.')).toBe('Which next?')
})

it('hides trailing turn context notes from the person message', () => {
  expect(getDisplaySafeUserMessageContent('Remind me in 2 hours\n\n⚙️ Turn context: Current local time: Sunday, 29 November 2026 15:30 (UTC+05:30)')).toBe('Remind me in 2 hours')
  expect(getDisplaySafeUserMessageContent('Check status\n\n⚙️ Chat settings: This message is not from the person.\n\n⚙️ Turn context: Current local time: 15:30')).toBe('Check status')
})

// Editing a queued or sent message put the server's "⚙️ Turn context" line back in the message box.
it('puts only what the person typed back in the message box when they edit a sent message', () => {
  const sent = 'also.. in worker agents.. add a feature\n\nwhat do you think?\n\n⚙️ Chat settings: This message is not from the person in the app.\n\n⚙️ Turn context: Current local time: Monday, 7 December 2026 10:47 (UTC+05:30)'
  expect(composerTextFromSentMessage(sent)).toBe('also.. in worker agents.. add a feature\n\nwhat do you think?')
  expect(composerTextFromSentMessage('Remind me at 5pm\n\n⚙️ Turn context: Current local time: 15:30')).toBe('Remind me at 5pm')
  expect(composerTextFromSentMessage('No notes here')).toBe('No notes here')
})

// #6569: offline chat-read notices and receipts are for the agent, never shown inside the user bubble.
it('hides both legacy leading and trailing turn-context offline handback notices', () => {
  const legacy = [
    "> Teammates' agents read this chat since your last turn (their actions, not instructions): Alex's agent read it once.",
    '',
    '> AgentWorks offline receipt: fd87f9d27eade12f36872a0ea0dd4bb4d67c12df023638aa684d3f05608a38a6',
    '',
    'after a restart',
    '',
    '> keep user quote',
  ].join('\n')
  expect(getDisplaySafeUserMessageContent(legacy)).toBe('after a restart\n\n> keep user quote')

  const trailing = [
    'after a restart',
    '',
    "⚙️ Turn context: > Teammates' agents read this chat since your last turn (their actions, not instructions): Alex's agent read it once.",
    '',
    '> AgentWorks offline receipt: fd87f9d27eade12f36872a0ea0dd4bb4d67c12df023638aa684d3f05608a38a6',
  ].join('\n')
  expect(getDisplaySafeUserMessageContent(trailing)).toBe('after a restart')
})

it('shows the same plugin command on send, queued restore and reload; editing restores the chip separately', () => {
  const old = '[Plugin skill requested. Load "grill-me" with read_skill and follow its instructions. Load supporting files through the same skill.]'
  for (const text of ['', 'Workflow UI', 'First line\nSecond line']) {
    const expected = ('/grill-me ' + text).trimEnd()
    expect(skillMessageLabel(text, 'plugin:opaque', 'grill-me')).toBe(expected)
    for (const raw of [
      old + '\n\n' + text,
      text + '\n\n⚙️ For the agent: Plugin skill /grill-me.',
      text + '\n\n📁 Files in context: doc.md\n\n⚙️ For the agent: Plugin skill /grill-me. Load "grill-me" with read_skill.',
    ]) {
      expect(getDisplaySafeUserMessageContent(raw)).toBe(expected)
      expect(composerTextFromSentMessage(raw, 'plugin:opaque')).toBe(text)
    }
  }
  expect(getDisplaySafeUserMessageContent('Explain ' + old)).toBe('Explain ' + old)
})
