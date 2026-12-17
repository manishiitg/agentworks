import { useState } from 'react'
import { Check, Copy, MessageCircle, ShieldCheck, X } from 'lucide-react'
import { copyToClipboard } from '../../utils/textUtils'
import { useVaultSetupDraft } from '../../components/integrations/useVaultSetupDraft'
import { useCompanyPageStore } from '../work/company/companyPageStore'

export function buildBrainAccessPrompts(folder?: string) {
  const target = (folder || '').trim()
  const folderRef = target ? `Brain folder "${target}"` : 'Brain folders'
  return [
    {
      id: 'inspect',
      label: 'Check who has access',
      prompt: target
        ? `List who has access to ${folderRef} using brain_access (action="list", folder_path="${target}").`
        : 'List who has access to Brain folders using brain_access (action="list").',
    },
    {
      id: 'change',
      label: 'Grant or revoke access',
      prompt: `Manage access for ${folderRef} using brain_access: grant <person> Reader, Editor, or Owner access, or revoke access as requested. Confirm the current list first.`,
    },
  ]
}

/**
 * Agentic Brain folder-access prompt bar (owner, 17 Dec 2026): replaces the folder-access UI tab
 * with copyable prompts users can paste in any chat (or send straight into their active project chat).
 */
export function KnowledgebaseAccessPromptBar({ folder, onClose }: { folder?: string; onClose?: () => void }) {
  const prompts = buildBrainAccessPrompts(folder)
  const [copiedId, setCopiedId] = useState<string | null>(null)
  const setup = useVaultSetupDraft()

  const openInChat = async (prompt: string) => {
    useCompanyPageStore.getState().setOpen(false)
    await setup.open(prompt)
  }

  return (
    <section
      aria-label="Manage Brain folder access in chat"
      data-testid="knowledgebase-access-prompts"
      className="border-b border-border bg-muted/25 px-4 py-3 text-xs"
    >
      <div className="flex items-start justify-between gap-2">
        <div className="flex items-center gap-1.5 font-medium text-foreground">
          <ShieldCheck className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span>Manage folder access in chat</span>
          {folder && <span className="truncate font-normal text-muted-foreground">· {folder}</span>}
        </div>
        {onClose && (
          <button
            type="button"
            aria-label="Close access prompts"
            onClick={onClose}
            className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <X className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        )}
      </div>
      <p className="mt-1 text-muted-foreground">
        Copy a prompt and paste it into any agent chat (or use CLI <code className="rounded bg-muted px-1 py-0.5 text-[11px] text-foreground">agentworks brain access list|grant|revoke</code>).
      </p>
      <div className="mt-2.5 grid gap-2 sm:grid-cols-2">
        {prompts.map(item => (
          <div key={item.id} className="flex flex-col justify-between gap-2 rounded-lg border border-border bg-background p-2.5">
            <div>
              <p className="font-medium text-foreground">{item.label}</p>
              <p className="mt-1 select-all text-[11px] leading-4 text-muted-foreground">{item.prompt}</p>
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                onClick={async () => {
                  const ok = await copyToClipboard(item.prompt)
                  if (ok) setCopiedId(item.id)
                }}
                className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted"
              >
                {copiedId === item.id ? <Check className="h-3 w-3 text-emerald-500" aria-hidden="true" /> : <Copy className="h-3 w-3" aria-hidden="true" />}
                {copiedId === item.id ? 'Copied' : 'Copy prompt'}
              </button>
              <button
                type="button"
                onClick={() => void openInChat(item.prompt)}
                className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <MessageCircle className="h-3 w-3" aria-hidden="true" />
                Open in chat
              </button>
            </div>
          </div>
        ))}
      </div>
      {setup.error && <p role="alert" className="mt-2 text-destructive">{setup.error}</p>}
    </section>
  )
}
