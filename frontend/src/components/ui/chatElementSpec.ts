import { z } from 'zod'
import { defineCatalog } from '@json-render/core'
import { schema } from '@json-render/react/schema'

export type ChatFileChange = { path: string; added?: number; removed?: number; summary?: string; href?: string }
export type ChatCheck = { name: string; status: 'passed' | 'failed' | 'running' | 'not_run'; detail?: string; href?: string }

export type ChatCard = { title: string; description?: string; image?: string; href?: string }
export type DiagramGroup = { id: string; title: string }
export type DiagramNode = {
  id: string
  title: string
  description?: string
  badge?: string
  code?: string
  group?: string
  items?: { title: string; description?: string }[]
  emphasis?: boolean
}
export type DiagramEdgeStyle = 'solid' | 'dashed' | 'error' | 'success'
export type DiagramEdge = { from: string; to: string; label?: string; bidirectional?: boolean; style?: DiagramEdgeStyle }

export type SwimlaneStep = { id: string; lane: string; title: string; description?: string }
export type DiagramParticipant = { id: string; title: string }
export type SequenceMessage = { from: string; to: string; label: string; reply?: boolean }

export type CompareItem = { label: string; value: string; code?: string; tone?: 'neutral' | 'positive' | 'negative' | 'warning' }
export type CompareColumn = { id: string; title: string; badge?: string; summary?: string; emphasis?: boolean; items: CompareItem[] }
export type SchemaField = { name: string; type: string; key?: 'pk' | 'fk' | 'unique' | 'index'; nullable?: boolean; note?: string }
export type SchemaEntity = { id: string; title: string; badge?: string; description?: string; emphasis?: boolean; fields: SchemaField[] }
export type SchemaRelation = { from: string; to: string; cardinality?: '1:1' | '1:N' | 'N:1' | 'N:M'; label?: string; dashed?: boolean }

export type ChatElement =
  | { type: 'file_changes'; title: string; files: ChatFileChange[] }
  | { type: 'checks'; title: string; checks: ChatCheck[] }
  | { type: 'image'; src: string; caption?: string }
  | { type: 'table'; title: string; headers: string[]; rows: (string | number)[][] }
  | { type: 'chart'; title: string; style: 'line' | 'bar'; unit?: string; data: { label: string; value: number }[] }
  | { type: 'timeline'; title: string; items: { when: string; title: string; detail?: string }[] }
  | { type: 'details'; title: string; body: string }
  | { type: 'cards'; title: string; layout: 'list' | 'grid'; items: ChatCard[] }
  | { type: 'swimlane'; title: string; lanes: DiagramParticipant[]; steps: SwimlaneStep[] }
  | { type: 'sequence'; title: string; participants: DiagramParticipant[]; messages: SequenceMessage[] }
  | { type: 'diagram'; title: string; direction: 'vertical' | 'horizontal'; groups?: DiagramGroup[]; nodes: DiagramNode[]; edges: DiagramEdge[] }
  | { type: 'compare'; title: string; columns: CompareColumn[] }
  | { type: 'schema'; title: string; direction: 'vertical' | 'horizontal'; entities: SchemaEntity[]; relations: SchemaRelation[] }

const text = (max: number) => z.string().min(1).max(max).refine(value => value.trim().length > 0, 'Use non-blank text')
const webURL = text(2048).refine(value => {
  if (/[\s<>\\\u0000-\u001f\u007f]/.test(value)) return false
  try { return ['http:', 'https:'].includes(new URL(value).protocol) } catch { return false }
})
export const workspaceCardImage = (value: string): boolean =>
  (/^(?:Crew|Workflow|Chats|_users|db\/assets|assets)\//.test(value) || (value.startsWith('/') && !value.startsWith('//'))) &&
  !/[\\\u0000-\u001f\u007f]/.test(value) && !value.split('/').some(part => part === '..' || part === '.')

const developerLink = z.union([webURL, text(2048).refine(workspaceCardImage)])
const lineCount = z.number().int().min(0).max(1e9)

const nodeID = text(48).regex(/^[a-zA-Z][a-zA-Z0-9_-]*$/)
const actor = z.strictObject({ id: nodeID, title: text(80) })
function uniqueIDs(items: { id: string }[], ctx: z.RefinementCtx) {
  const seen = new Set<string>()
  items.forEach(({ id }, index) => {
    if (seen.has(id)) ctx.addIssue({ code: 'custom', path: [index, 'id'], message: 'Use a unique ID' })
    seen.add(id)
  })
}

function checkReferences(
  ctx: z.RefinementCtx,
  list: string,
  records: Record<string, string | boolean | undefined>[],
  fields: string[],
  targets: { id: string }[],
  targetList: string,
) {
  const ids = new Set(targets.map(item => item.id))
  records.forEach((record, index) => {
    for (const field of fields) {
      if (!ids.has(String(record[field]))) {
        ctx.addIssue({ code: 'custom', path: [list, index, field], message: `Use an ID from ${targetList}` })
      }
    }
  })
}

const actors = z.array(actor).min(1).max(6).superRefine(uniqueIDs)

export const chatWidgetSchemas = {
  file_changes: z.strictObject({ title: text(160), files: z.array(z.strictObject({
    path: text(2048), added: lineCount.optional(), removed: lineCount.optional(), summary: text(1000).optional(), href: developerLink.optional(),
  })).min(1).max(30) }),
  checks: z.strictObject({ title: text(160), checks: z.array(z.strictObject({
    name: text(160), status: z.enum(['passed', 'failed', 'running', 'not_run']), detail: text(4000).optional(), href: developerLink.optional(),
  })).min(1).max(30) }),
  image: z.strictObject({ src: z.union([webURL, text(2048).refine(workspaceCardImage)]), caption: text(1000).optional() }),
  table: z.strictObject({ title: text(160), headers: z.array(text(80)).min(1).max(20),
    rows: z.array(z.array(z.union([z.string().max(2000), z.number().finite()])).max(20)).min(1).max(100),
  }).refine(value => value.rows.every(row => row.length === value.headers.length)),
  chart: z.strictObject({ title: text(160), style: z.enum(['line', 'bar']), unit: text(40).optional(),
    data: z.array(z.strictObject({ label: text(80), value: z.number().finite().min(-1e15).max(1e15) })).min(1).max(30) }),
  timeline: z.strictObject({ title: text(160), items: z.array(z.strictObject({ when: text(80), title: text(160), detail: text(1500).optional() })).min(1).max(20) }),
  details: z.strictObject({ title: text(160), body: text(12000) }),
  cards: z.strictObject({ title: text(160), layout: z.enum(['list', 'grid']).default('list'), items: z.array(z.strictObject({
    title: text(160), description: text(1000).optional(), image: z.union([webURL, text(2048).refine(workspaceCardImage)]).optional(),
    href: webURL.transform(value => new URL(value).href).optional(),
  })).min(1).max(12) }),
  diagram: z.strictObject({ title: text(160), direction: z.enum(['vertical', 'horizontal']).default('vertical'),
    groups: z.array(actor).max(6).superRefine(uniqueIDs).optional(),
    nodes: z.array(z.strictObject({ id: nodeID, title: text(100), description: text(280).optional(), badge: text(32).optional(), code: text(120).optional(), group: nodeID.optional(), emphasis: z.boolean().optional(),
      items: z.array(z.strictObject({ title: text(80), description: text(160).optional() })).min(1).max(6).optional(),
    })).min(1).max(16).superRefine(uniqueIDs),
    edges: z.array(z.strictObject({ from: nodeID, to: nodeID, label: text(80).optional(), bidirectional: z.boolean().optional(), style: z.enum(['solid', 'dashed', 'error', 'success']).optional() })).max(24).default([]),
  }).superRefine((value, ctx) => {
    checkReferences(ctx, 'edges', value.edges, ['from', 'to'], value.nodes, 'nodes')
    const groupIDs = new Set((value.groups ?? []).map(group => group.id))
    value.nodes.forEach((node, index) => {
      if (node.group && !groupIDs.has(node.group)) {
        ctx.addIssue({ code: 'custom', path: ['nodes', index, 'group'], message: 'Use an ID from groups' })
      }
    })
  }),
  swimlane: z.strictObject({ title: text(160), lanes: actors,
    steps: z.array(z.strictObject({ id: nodeID, lane: nodeID, title: text(100), description: text(280).optional() })).min(1).max(16).superRefine(uniqueIDs),
  }).superRefine((value, ctx) => checkReferences(ctx, 'steps', value.steps, ['lane'], value.lanes, 'lanes')),
  sequence: z.strictObject({ title: text(160), participants: actors,
    messages: z.array(z.strictObject({ from: nodeID, to: nodeID, label: text(120), reply: z.boolean().optional() })).min(1).max(24),
  }).superRefine((value, ctx) => checkReferences(ctx, 'messages', value.messages, ['from', 'to'], value.participants, 'participants')),
  compare: z.strictObject({ title: text(160),
    columns: z.array(z.strictObject({
      id: nodeID, title: text(80), badge: text(32).optional(), summary: text(240).optional(), emphasis: z.boolean().optional(),
      items: z.array(z.strictObject({
        label: text(80), value: text(280), code: text(120).optional(), tone: z.enum(['neutral', 'positive', 'negative', 'warning']).optional(),
      })).min(1).max(12),
    })).min(2).max(3).superRefine(uniqueIDs),
  }),
  schema: z.strictObject({ title: text(160), direction: z.enum(['vertical', 'horizontal']).default('horizontal'),
    entities: z.array(z.strictObject({
      id: nodeID, title: text(80), badge: text(32).optional(), description: text(200).optional(), emphasis: z.boolean().optional(),
      fields: z.array(z.strictObject({
        name: text(64), type: text(48), key: z.enum(['pk', 'fk', 'unique', 'index']).optional(), nullable: z.boolean().optional(), note: text(120).optional(),
      })).min(1).max(16),
    })).min(1).max(12).superRefine(uniqueIDs),
    relations: z.array(z.strictObject({
      from: nodeID, to: nodeID, cardinality: z.enum(['1:1', '1:N', 'N:1', 'N:M']).optional(), label: text(60).optional(), dashed: z.boolean().optional(),
    })).max(24).default([]),
  }).superRefine((value, ctx) => checkReferences(ctx, 'relations', value.relations, ['from', 'to'], value.entities, 'entities')),
}

// A deliberately compact chat catalog; registered widgets keep their existing
// presentation. No executable actions, bindings, arbitrary markup or page layouts.
export const chatVisualCatalog = defineCatalog(schema, {
  components: {
    file_changes: { props: chatWidgetSchemas.file_changes, slots: [], description: 'Observed changed files, optional measured line counts and existing file or diff links.' },
    checks: { props: chatWidgetSchemas.checks, slots: [], description: 'Observed checks with explicit passed, failed, running or not_run state and collapsed details.' },
    image: { props: chatWidgetSchemas.image, slots: [], description: 'An inline image from an authorized workspace file or HTTP(S), with optional caption.' },
    table: { props: chatWidgetSchemas.table, slots: [], description: 'A compact table of saved values with named columns.' },
    chart: { props: chatWidgetSchemas.chart, slots: [], description: 'A compact line or bar chart of observed numbers.' },
    timeline: { props: chatWidgetSchemas.timeline, slots: [], description: 'Saved events in supplied order.' },
    details: { props: chatWidgetSchemas.details, slots: [], description: 'Initially collapsed supporting Markdown.' },
    cards: { props: chatWidgetSchemas.cards, slots: [], description: 'Image and text options in list or grid layout.' },
    diagram: { props: chatWidgetSchemas.diagram, slots: [], description: 'A flow or architecture with themed nodes and connectors.' },
    swimlane: { props: chatWidgetSchemas.swimlane, slots: [], description: 'Who performs each step, in supplied execution order.' },
    sequence: { props: chatWidgetSchemas.sequence, slots: [], description: 'Ordered calls and replies between named participants.' },
    compare: { props: chatWidgetSchemas.compare, slots: [], description: 'Side-by-side comparison or Before vs After columns with toned points and optional code cues.' },
    schema: { props: chatWidgetSchemas.schema, slots: [], description: 'Data model or entity-relationship diagram with typed fields, keys, and relations.' },
  },
  actions: {},
})

export function validateChatWidget(type: string, props: unknown): ChatElement | null {
  if (!Object.hasOwn(chatWidgetSchemas, type)) return null
  const result = chatWidgetSchemas[type as keyof typeof chatWidgetSchemas].safeParse(props)
  return result.success ? { ...result.data, type } as ChatElement : null
}
