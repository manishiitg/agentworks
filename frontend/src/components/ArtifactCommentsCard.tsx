import { MessageSquare } from 'lucide-react'
import type { ArtifactCommentsMessage } from '../utils/artifactCommentsMessage'

/** Comments sent from an Artifact, as they show in the chat (#7183). */
export function ArtifactCommentsCard({ message }: { message: ArtifactCommentsMessage }) {
  const count = message.comments.length
  return <div data-theme-message-body="" className="w-[26rem] max-w-full rounded-2xl border border-border bg-muted p-3 text-left text-[length:calc(14px*var(--chat-scale,1))] leading-[calc(20px*var(--chat-scale,1))] text-foreground">
    <div className="flex items-center gap-2.5">
      <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-warning/20 text-warning"><MessageSquare className="h-4 w-4" aria-hidden="true" /></span>
      <span className="min-w-0">
        <b className="block truncate font-semibold">{count > 1 ? `${count} comments` : 'Comment'} on the page</b>
        <span className="block truncate text-xs text-muted-foreground">{message.title}</span>
      </span>
    </div>
    {message.comments.map((comment, index) => <div key={index} className="mt-2.5 border-l-2 border-warning pl-2.5">
      {comment.pin && <a className="float-right ml-2 text-xs underline" href={comment.pin} target="_blank" rel="noopener noreferrer">View pin</a>}
      {comment.quote && <span className="block line-clamp-2 text-xs text-muted-foreground">{comment.quote}</span>}
      <p className="whitespace-pre-wrap [overflow-wrap:anywhere]">{comment.text}</p>
    </div>)}
  </div>
}
