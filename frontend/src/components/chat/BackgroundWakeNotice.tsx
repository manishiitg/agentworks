import React from 'react'

// The backend marks only native automatic continuation inputs. Never classify
// a person's message by its text, even if they paste an internal prompt.
export function isAutomaticContinueNotice(kind: unknown): boolean {
  return ['background_command_finished', 'background_work_finished', 'app_restarted', 'usage_limit_reset', 'plan_open', 'agent_task', 'worker_added', 'worker_mode_on', 'worker_removed', 'worker_mode_off', 'chat_removed'].includes(String(kind))
}

export function BackgroundWakeNotice({ metadata, details = '' }: { metadata?: Record<string, unknown>; details?: string }) {
  const kind = metadata?.system_notice_kind
  if (!isAutomaticContinueNotice(kind)) return null
  const continuation = kind === 'app_restarted' || kind === 'usage_limit_reset' || kind === 'plan_open' || kind === 'agent_task' || kind === 'worker_added' || kind === 'worker_mode_on' || kind === 'worker_removed' || kind === 'worker_mode_off' || kind === 'chat_removed'
  const failed = metadata?.background_failed === true
  const output = continuation ? details : typeof metadata?.background_output === 'string' ? metadata.background_output : ''
  const label = kind === 'background_command_finished' ? 'Background command' : 'Background work'
  const line = kind === 'app_restarted' ? '↻ App restarted, the agent is continuing' : kind === 'usage_limit_reset' ? '⏱ Usage limit reset, the agent is continuing' : kind === 'plan_open' ? '↻ The plan still has open steps, the agent is continuing' : kind === 'agent_task' ? '↻ An open agent task needs a reply, the agent is continuing' : kind === 'worker_added' ? 'A chat under this agent became its worker; its questions now come here' : kind === 'worker_mode_on' ? 'This chat is now a worker; its questions go to the chat above it' : kind === 'worker_removed' ? 'A chat under this agent is no longer its worker' : kind === 'worker_mode_off' ? 'This chat is no longer a worker; its questions come to you' : kind === 'chat_removed' ? 'A chat under this agent was deleted' : `${failed ? '✗' : '✓'} ${label} finished${failed ? ' with an error' : ''}, the agent is continuing`
  // One quiet line; the details open from the same line (owner, 26 Nov: the restart took too much room).
  if (!output) return <div className="my-1.5 text-xs text-muted-foreground" role="status" data-testid="background-wake-notice">{line}</div>
  return <details className="my-1.5 text-xs text-muted-foreground" role="status" data-testid="background-wake-notice">
    <summary className="cursor-pointer list-none hover:text-foreground [&::-webkit-details-marker]:hidden">{line} <span className="underline-offset-2 hover:underline">· {continuation ? 'details' : 'output'}</span></summary>
    <pre className="mt-2 max-h-64 overflow-auto whitespace-pre-wrap break-words font-mono text-xs">{output}</pre>
  </details>
}
