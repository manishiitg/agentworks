import { useEffect, useState } from 'react'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { getAccountScopedStorageKey } from '../../utils/chatIdentity'
import { useChatStore } from '../../stores/useChatStore'
import { teamRequest, type TeamKitView, type TeamTabView, type TeamTarget } from './teamApi'

type KitSectionFilter = 'instructions' | 'skills' | 'tools' | 'commands'

type RowSpec = {
  id: 'rules' | 'tools' | 'agent' | 'commands'
  title: string
  subtitle: string
  done: boolean
  status: string
  cta: string
  onAction: () => void
}

const NO_CHAT_TOAST = 'Open one of your own agent chats in this project, then try again. Nothing was sent.'

const readHidden = (storageKey: string): boolean => {
  try {
    return localStorage.getItem(storageKey) === '1'
  } catch {
    return false
  }
}

const writeHidden = (storageKey: string, hidden: boolean) => {
  try {
    localStorage.setItem(storageKey, hidden ? '1' : '0')
  } catch {
    /* ignore storage errors */
  }
}

/**
 * Compact, collapsible guide inside Team › Kit showing how existing Team primitives
 * (TEAM_INSTRUCTIONS.md, shared tools/secrets/skills, an online review/deploy agent,
 * and saved Team commands) connect without introducing any new backend concepts (#5897).
 */
export function TeamHowWeShipCard({
  view,
  tabView,
  target,
  projectId,
  folder,
  refreshKey,
  onFilter,
  onOpenAgents,
  onNotice,
}: {
  view: TeamKitView
  tabView?: TeamTabView
  target: TeamTarget
  projectId: string
  folder?: string
  refreshKey: number
  onFilter: (filter: KitSectionFilter) => void
  onOpenAgents: () => void
  onNotice: (message: string) => void
}) {
  const storageKey = getAccountScopedStorageKey(
    `agentworks:team-how-we-ship-hidden:${target.connection || 'local'}:${target.project}`,
  )
  const [collapsed, setCollapsed] = useState(() => readHidden(storageKey))
  const [sharedCounts, setSharedCounts] = useState<{ commands: number; skills: number }>({ commands: 0, skills: 0 })

  useEffect(() => {
    setCollapsed(readHidden(storageKey))
  }, [storageKey])

  const prefix = folder === undefined ? '' : folder === '.' ? '' : `${folder}/`
  useEffect(() => {
    if (folder === undefined) {
      setSharedCounts({ commands: 0, skills: 0 })
      return
    }
    let active = true
    const cmdDir = `${prefix}commands/`
    const skillDir = `${prefix}shared-skills/`
    const load = () => {
      void teamRequest<{ files?: { path: string }[] }>(target, '/files')
        .then(data => {
          if (!active) return
          const files = data.files ?? []
          const commands = files.filter(f => f.path.startsWith(cmdDir) && f.path.endsWith('.json')).length
          const skills = files.filter(f => f.path.startsWith(skillDir) && f.path.endsWith('.json')).length
          setSharedCounts({ commands, skills })
        })
        .catch(() => {
          if (active) setSharedCounts({ commands: 0, skills: 0 })
        })
    }
    load()
    window.addEventListener('agentworks:team-updated', load)
    return () => {
      active = false
      window.removeEventListener('agentworks:team-updated', load)
    }
  }, [target.project, target.connection, target.folderId, folder, prefix, refreshKey]) // eslint-disable-line react-hooks/exhaustive-deps

  const toggleCollapsed = () => {
    setCollapsed(prev => {
      const next = !prev
      writeHidden(storageKey, next)
      return next
    })
  }

  const askInChat = (prompt: string, confirmation: string) => {
    if (sendToOpenChat(projectId, prompt)) {
      onNotice(confirmation)
      return
    }
    useChatStore.getState().addToast(NO_CHAT_TOAST, 'info')
  }

  const items = view.items ?? []
  const hasRules = items.some(
    item => item.section === 'instructions' || item.kind === 'instructions' || item.id === 'TEAM_INSTRUCTIONS.md',
  )

  const toolItems = items.filter(item => item.section === 'tools')
  const toolCount = toolItems.filter(item => item.kind !== 'key').length
  const keyCount = toolItems.filter(item => item.kind === 'key').length
  const skillCount = items.filter(item => item.section === 'skills').length + sharedCounts.skills
  const hasToolsOrSkills = toolCount + keyCount + skillCount > 0
  const toolParts = [
    toolCount > 0 ? `${toolCount} ${toolCount === 1 ? 'tool' : 'tools'}` : '',
    keyCount > 0 ? `${keyCount} ${keyCount === 1 ? 'key' : 'keys'}` : '',
    skillCount > 0 ? `${skillCount} ${skillCount === 1 ? 'skill' : 'skills'}` : '',
  ].filter(Boolean)

  const serverAgents = (tabView?.reachable ?? []).filter(
    agent => agent.place === 'server' || Boolean(agent.online_project),
  )
  const fallbackServerAgents = serverAgents.length
    ? serverAgents
    : (tabView?.agents ?? [])
        .filter(agent => agent.place === 'server' && agent.in_team)
        .map(agent => ({ name: agent.name, online: agent.online }))
  const onlineProjects = tabView?.online_projects ?? []
  const hasOnlineAgent = fallbackServerAgents.length > 0 || onlineProjects.length > 0
  const agentStatus =
    fallbackServerAgents.length === 1
      ? `✓ ${fallbackServerAgents[0].name} · ${fallbackServerAgents[0].online ? 'Online' : 'Server'}`
      : fallbackServerAgents.length > 1
        ? `✓ ${fallbackServerAgents.length} online agents`
        : onlineProjects.length > 0
          ? `✓ ${onlineProjects[0].name} · Online`
          : 'No online agent yet'

  const hasCommands = sharedCounts.commands > 0

  const rows: RowSpec[] = [
    {
      id: 'rules',
      title: 'Company rules & best practices',
      subtitle: "Written once in TEAM_INSTRUCTIONS.md — every teammate's agent reads it automatically.",
      done: hasRules,
      status: hasRules ? '✓ Set · Everyone gets it' : 'Not set yet',
      cta: hasRules ? 'View rules' : 'Set up with agent',
      onAction: () => {
        if (hasRules) {
          onFilter('instructions')
          return
        }
        askInChat(
          "Help me write our company's security rules, coding/brand standards, and approval process in TEAM_INSTRUCTIONS.md.",
          'Asked your agent to help write TEAM_INSTRUCTIONS.md.',
        )
      },
    },
    {
      id: 'tools',
      title: 'Shared tools, secrets & skills',
      subtitle: 'Approved MCP connections, Vault secret names, and deploy/review skills shared with the Team.',
      done: hasToolsOrSkills,
      status: hasToolsOrSkills ? `✓ ${toolParts.join(' · ')}` : 'Nothing shared yet',
      cta: hasToolsOrSkills ? 'Manage' : 'Share tool or key',
      onAction: () => {
        if (hasToolsOrSkills) {
          onFilter(toolCount + keyCount > 0 ? 'tools' : 'skills')
          return
        }
        askInChat(
          'Help me share our company MCP tools (like GitHub or Jenkins), Vault secret names, or a deploy skill with this Team.',
          'Asked your agent to help share tools, keys, or skills with this Team.',
        )
      },
    },
    {
      id: 'agent',
      title: 'Online review / deploy agent',
      subtitle: 'Always-on Team agent that checks work against company rules, runs CI/CD deploys, and asks via Needs-you.',
      done: hasOnlineAgent,
      status: agentStatus,
      cta: hasOnlineAgent ? 'Open Agents' : 'Set up online agent',
      onAction: () => {
        if (hasOnlineAgent) {
          onOpenAgents()
          return
        }
        askInChat(
          "Help me set up an always-on online agent in this Team that reviews teammates' work against TEAM_INSTRUCTIONS.md and handles deployments using our company tools, asking for Needs-you approval before prod.",
          'Asked your agent to help set up an online review/deploy agent for this Team.',
        )
      },
    },
    {
      id: 'commands',
      title: '1-click shortcuts for teammates',
      subtitle: 'Saved Team commands so non-devs can check policies or ship without knowing git or CI.',
      done: hasCommands,
      status: hasCommands
        ? `✓ ${sharedCounts.commands} ${sharedCounts.commands === 1 ? 'shortcut' : 'shortcuts'}`
        : 'No shortcuts yet',
      cta: hasCommands ? 'Manage' : 'Add shortcut',
      onAction: () => {
        if (hasCommands) {
          onFilter('commands')
          return
        }
        askInChat(
          'Help me add saved Team commands (like "Review against company rules" and "Deploy to staging") so any teammate can run them in one click.',
          'Asked your agent to help add saved Team command shortcuts.',
        )
      },
    },
  ]

  const readyCount = rows.filter(row => row.done).length
  const pillClass =
    readyCount === rows.length
      ? 'border-emerald-500/35 bg-emerald-500/10 text-emerald-500'
      : 'border-amber-500/35 bg-amber-500/10 text-amber-500'

  return (
    <section
      aria-label="How this team builds & ships"
      className="rounded-xl border border-border bg-card px-4 py-3 text-sm"
    >
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="font-semibold">How this team builds &amp; ships</h3>
            <span className={`inline-flex items-center rounded-full border px-2 py-0.5 text-[11px] font-medium whitespace-nowrap ${pillClass}`}>
              {readyCount} of {rows.length} ready
            </span>
          </div>
          {!collapsed && (
            <p className="mt-0.5 text-xs text-muted-foreground">
              Uses your existing Team features — rules, shared tools/keys/skills, an online review/deploy agent, and 1-click commands.
            </p>
          )}
        </div>
        <button
          type="button"
          aria-expanded={!collapsed}
          onClick={toggleCollapsed}
          className="shrink-0 rounded-lg px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          {collapsed ? 'Show' : 'Hide'}
        </button>
      </div>

      {!collapsed && (
        <ol className="mt-3 space-y-1.5">
          {rows.map((row, index) => (
            <li
              key={row.id}
              data-how-we-ship-row={row.id}
              data-ready={row.done ? 'true' : 'false'}
              className="flex flex-wrap items-center gap-2.5 rounded-lg border border-border bg-muted/20 px-3 py-2 sm:flex-nowrap"
            >
              <span
                aria-hidden="true"
                className={`grid h-5 w-5 shrink-0 place-items-center rounded-full border text-[11px] font-semibold ${
                  row.done
                    ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-500'
                    : 'border-border bg-background text-muted-foreground'
                }`}
              >
                {row.done ? '✓' : index + 1}
              </span>
              <div className="min-w-0 flex-1">
                <div className="truncate text-[13px] font-medium">{row.title}</div>
                <p className="text-[11px] text-muted-foreground">{row.subtitle}</p>
              </div>
              <div className="flex w-full shrink-0 items-center justify-between gap-2 pl-7 sm:w-auto sm:justify-end sm:pl-0">
                <span className={`max-w-[180px] truncate text-[11px] ${row.done ? 'font-medium text-emerald-500' : 'text-amber-500'}`}>
                  {row.status}
                </span>
                <button
                  type="button"
                  onClick={row.onAction}
                  className={
                    row.done
                      ? 'shrink-0 rounded-lg border border-border px-2.5 py-1 text-xs font-medium hover:bg-muted'
                      : 'shrink-0 rounded-lg bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90'
                  }
                >
                  {row.cta}
                </button>
              </div>
            </li>
          ))}
        </ol>
      )}
    </section>
  )
}
