import { getDisplaySafeUserMessageContent } from './chatMessageContent'

export type ArtifactCommentsMessage = { title: string; comments: { quote: string; text: string }[] }

/** Comments sent from an Artifact (dashboard_comments.go writes the message); null for any other message. */
export function artifactCommentsMessage(content: string): ArtifactCommentsMessage | null {
  if (!content.includes('⚙️ For the agent: these are comments')) return null
  const [head, ...blocks] = getDisplaySafeUserMessageContent(content).split(/\n\s*\n/)
  const title = /^(?:Comment|\d+ comments) on “([\s\S]*)”$/.exec(head)?.[1]
  if (title === undefined || !blocks.length) return null
  return {
    title,
    comments: blocks.map(block => {
      const [, quote = '', text] = /^(?:> (.*)\n)?([\s\S]*)$/.exec(block)!
      return { quote, text }
    }),
  }
}
