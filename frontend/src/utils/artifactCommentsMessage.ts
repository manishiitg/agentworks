import { getDisplaySafeUserMessageContent } from './chatMessageContent'

export type ArtifactCommentsMessage = { title: string; comments: { quote: string; text: string; pin?: string }[] }

/** Comments sent from an Artifact (dashboard_comments.go writes the message); null for any other message. */
export function artifactCommentsMessage(content: string): ArtifactCommentsMessage | null {
  if (!content.includes('⚙️ For the agent: these are comments')) return null
  const [head, ...blocks] = getDisplaySafeUserMessageContent(content).split(/\n\s*\n/)
  const title = /^(?:Comment|\d+ comments) on “([\s\S]*)”$/.exec(head)?.[1]
  if (title === undefined || !blocks.length) return null
  const details = content.split('⚙️ For the agent: these are comments')[1] ?? ''
  const pins = new Map<number, string>()
  for (const hit of details.matchAll(/^([0-9]+)\. comment_id ([ct]-[a-f0-9]{12}) [^\n]*\nPin: (\/d\/[a-z0-9]{10}#comment-\2)$/gm)) pins.set(Number(hit[1]), hit[3])
  return {
    title,
    comments: blocks.map((block, index) => {
      const [, quote = '', text] = /^(?:> (.*)\n)?([\s\S]*)$/.exec(block)!
      return { quote, text, pin: pins.get(index + 1) }
    }),
  }
}
