import { useId, useMemo, useRef } from 'react'
import dagre from 'dagre'
import { ChatDiagramFrame, useDiagramViewportWidth } from './ChatDiagramFrame'
import type { ChatElement, SchemaEntity, SchemaField, SchemaRelation } from './chatElementSpec'

type Point = { x: number; y: number }
type Spec = Extract<ChatElement, { type: 'schema' }>
type Direction = 'vertical' | 'horizontal'

const KEY_BADGE: Record<NonNullable<SchemaField['key']>, { text: string; className: string }> = {
  pk: { text: 'PK', className: 'border-amber-500/40 bg-amber-500/15 text-amber-700 dark:text-amber-300' },
  fk: { text: 'FK', className: 'border-sky-500/40 bg-sky-500/15 text-sky-700 dark:text-sky-300' },
  unique: { text: 'UQ', className: 'border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300' },
  index: { text: 'IDX', className: 'border-border bg-muted/70 text-muted-foreground' },
}

function textLines(value: string, units: number, limit: number) {
  const length = Array.from(value).reduce((sum, char) => sum + ((char.codePointAt(0) ?? 0) > 255 ? 2 : 1), 0)
  return Math.min(limit, Math.max(1, Math.ceil(length / Math.max(1, units))))
}

function relationText(relation: SchemaRelation) {
  return [relation.cardinality, relation.label].filter(Boolean).join(' · ')
}

function entitySize(entity: SchemaEntity, baseWidth = 264) {
  const maxFieldWidth = Math.max(
    baseWidth,
    ...entity.fields.map(field => {
      const keyWidth = field.key ? 34 : 0
      const textWidth = (field.name.length + (field.nullable ? 1 : 0) + field.type.length) * 7.2 + 52 + keyWidth
      return Math.min(340, Math.ceil(textWidth))
    }),
  )
  const width = Math.max(baseWidth, maxFieldWidth)
  const headerHeight = 40 + (entity.description ? 6 + textLines(entity.description, (width - 28) / 6.2, 2) * 16 : 0)
  const fieldsHeight = entity.fields.reduce(
    (sum, field) => sum + 28 + (field.note ? 16 * textLines(field.note, (width - 28) / 6.2, 2) + 2 : 0),
    12,
  )
  return { width, height: headerHeight + fieldsHeight }
}

function roundedPath(points: Point[]) {
  if (!points.length) return ''
  let path = `M${points[0].x},${points[0].y}`
  for (let i = 1; i < points.length - 1; i++) {
    const before = points[i - 1], at = points[i], after = points[i + 1]
    const incoming = Math.hypot(at.x - before.x, at.y - before.y) || 1
    const outgoing = Math.hypot(after.x - at.x, after.y - at.y) || 1
    const radius = Math.min(12, incoming / 2, outgoing / 2)
    const x1 = at.x - (at.x - before.x) / incoming * radius, y1 = at.y - (at.y - before.y) / incoming * radius
    const x2 = at.x + (after.x - at.x) / outgoing * radius, y2 = at.y + (after.y - at.y) / outgoing * radius
    path += ` L${x1},${y1} Q${at.x},${at.y} ${x2},${y2}`
  }
  const last = points[points.length - 1]
  return path + ` L${last.x},${last.y}`
}

function buildSchemaLayout(
  definition: Pick<Spec, 'entities' | 'relations'>,
  direction: Direction,
  options: { baseWidth: number; nodesep: number; ranksep: number; margin: number; maxLabelWidth: number },
) {
  const graph = new dagre.graphlib.Graph({ multigraph: true })
  graph.setGraph({
    rankdir: direction === 'horizontal' ? 'LR' : 'TB',
    nodesep: options.nodesep,
    ranksep: options.ranksep,
    marginx: options.margin,
    marginy: options.margin,
  })
  graph.setDefaultEdgeLabel(() => ({}))
  const id = (value: string) => `entity:${value}`
  definition.entities.forEach(entity => graph.setNode(id(entity.id), entitySize(entity, options.baseWidth)))
  definition.relations.forEach((relation, index) => {
    const label = relationText(relation)
    const width = label ? Math.min(options.maxLabelWidth, Math.max(64, label.length * 7.5 + 20)) : 0
    graph.setEdge(id(relation.from), id(relation.to), {
      width, height: label ? textLines(label, (width - 16) / 7, 2) * 16 + 10 : 0, labelpos: 'c',
    }, String(index))
  })
  dagre.layout(graph)
  return {
    direction,
    width: Math.ceil(graph.graph().width ?? 312),
    height: Math.ceil(graph.graph().height ?? 140),
    entities: definition.entities.map(entity => {
      const position = graph.node(id(entity.id))
      return { entity, ...entitySize(entity, options.baseWidth), x: position.x, y: position.y }
    }),
    relations: definition.relations.map((relation, index) => {
      const route = graph.edge({ v: id(relation.from), w: id(relation.to), name: String(index) })
      return {
        relation,
        label: relationText(relation),
        points: route.points as Point[],
        x: route.x ?? 0,
        y: route.y ?? 0,
        width: route.width ?? 0,
        height: route.height ?? 0,
      }
    }),
  }
}

export function ChatSchema({ spec }: { spec: Spec }) {
  const arrow = `chat-schema-arrow-${useId().replace(/[^a-zA-Z0-9_-]/g, '')}`
  const region = useRef<HTMLDivElement>(null)
  const viewportWidth = useDiagramViewportWidth(region)
  const layoutSource = JSON.stringify({
    direction: spec.direction,
    entities: spec.entities,
    relations: spec.relations,
    viewportWidth,
  })
  const layout = useMemo(() => {
    try {
      const definition = JSON.parse(layoutSource) as Pick<Spec, 'direction' | 'entities' | 'relations'> & { viewportWidth: number | null }
      const available = definition.viewportWidth
      const tbWidth = available ? Math.max(220, Math.min(280, available - 48)) : 264
      const tbMaxLabel = available ? Math.min(240, Math.max(120, available - 48)) : 220
      if (definition.direction === 'horizontal') {
        const normal = buildSchemaLayout(definition, 'horizontal', {
          baseWidth: 264, nodesep: 32, ranksep: 56, margin: 24, maxLabelWidth: 200,
        })
        if (!available || normal.width <= available) return normal
        const compact = buildSchemaLayout(definition, 'horizontal', {
          baseWidth: 224, nodesep: 24, ranksep: 40, margin: 16, maxLabelWidth: 160,
        })
        if (compact.width <= available) return compact
        const vertical = buildSchemaLayout(definition, 'vertical', {
          baseWidth: tbWidth, nodesep: 28, ranksep: 44, margin: 20, maxLabelWidth: tbMaxLabel,
        })
        if (vertical.width <= available || vertical.width < compact.width) return vertical
        return compact
      }
      return buildSchemaLayout(definition, 'vertical', {
        baseWidth: tbWidth, nodesep: 32, ranksep: 48, margin: 24, maxLabelWidth: tbMaxLabel,
      })
    } catch { return null }
  }, [layoutSource])

  if (!layout) return <p className="my-4 text-sm text-muted-foreground">This schema could not be arranged. Try fewer relations.</p>

  return (
    <ChatDiagramFrame
      title={spec.title}
      width={layout.width}
      height={layout.height}
      direction={layout.direction}
      viewportRef={region}
      description={
        <ul>
          {spec.relations.map((relation, index) => (
            <li key={index}>
              {spec.entities.find(entity => entity.id === relation.from)?.title}
              {relation.cardinality ? ` (${relation.cardinality})` : ''} relates to{' '}
              {spec.entities.find(entity => entity.id === relation.to)?.title}
              {relation.label ? `: ${relation.label}` : ''}
            </li>
          ))}
        </ul>
      }
    >
      <svg className="pointer-events-none absolute inset-0 text-muted-foreground/75" width={layout.width} height={layout.height} aria-hidden="true">
        <defs>
          <marker id={arrow} viewBox="0 0 8 8" refX="8" refY="4" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
            <path d="M0 0L8 4L0 8Z" fill="currentColor" />
          </marker>
        </defs>
        {layout.relations.map(({ relation, points }, index) => (
          <path
            key={index}
            data-schema-relation={index}
            d={roundedPath(points)}
            fill="none"
            stroke="currentColor"
            strokeWidth="1.5"
            strokeDasharray={relation.dashed ? '6 4' : undefined}
            markerEnd={`url(#${arrow})`}
          />
        ))}
      </svg>
      {layout.relations.map(({ label, x, y, width, height }, index) => label && (
        <div
          key={index}
          data-schema-relation-label={index}
          title={label}
          className="absolute flex items-center justify-center rounded-md border border-border bg-background px-2 text-center font-mono text-[11px] leading-4 text-muted-foreground"
          style={{ left: x - width / 2, top: y - height / 2, width, height }}
        >
          <span className="line-clamp-2 break-words">{label}</span>
        </div>
      ))}
      {layout.entities.map(({ entity, x, y, width, height }) => (
        <section
          key={entity.id}
          data-schema-entity={entity.id}
          aria-label={entity.title}
          className={`absolute flex flex-col overflow-hidden rounded-xl border shadow-sm ${
            entity.emphasis
              ? 'border-primary/40 bg-card text-card-foreground'
              : 'border-border bg-card text-card-foreground'
          }`}
          style={{ left: x - width / 2, top: y - height / 2, width, height }}
        >
          <header className={`border-b px-3.5 py-2.5 ${entity.emphasis ? 'border-primary/25 bg-primary/10' : 'border-border bg-muted/40'}`}>
            <div className="flex items-center justify-between gap-2">
              <span className="min-w-0 flex-1 truncate font-mono text-xs font-semibold leading-5 text-foreground">
                {entity.title}
              </span>
              {entity.badge && (
                <span data-schema-entity-badge className="shrink-0 rounded-full border border-border/80 bg-background/80 px-2 py-0.5 text-[10px] font-medium leading-3 text-muted-foreground">
                  {entity.badge}
                </span>
              )}
            </div>
            {entity.description && (
              <p className="mt-1 line-clamp-2 break-words text-[11px] leading-4 text-muted-foreground">{entity.description}</p>
            )}
          </header>
          <ul className="divide-y divide-border/50 px-3.5 py-1">
            {entity.fields.map((field, index) => (
              <li key={index} data-schema-field={field.name} className="py-1.5">
                <div className="flex items-center justify-between gap-2 text-xs leading-4">
                  <div className="flex min-w-0 items-center gap-1.5">
                    {field.key && (
                      <span
                        data-schema-field-key={field.key}
                        className={`shrink-0 rounded border px-1 py-0.5 font-mono text-[9px] font-semibold leading-none ${KEY_BADGE[field.key].className}`}
                      >
                        {KEY_BADGE[field.key].text}
                      </span>
                    )}
                    <span className="truncate font-mono text-foreground">
                      {field.name}{field.nullable ? '?' : ''}
                    </span>
                  </div>
                  <span className="shrink-0 font-mono text-[11px] text-muted-foreground">{field.type}</span>
                </div>
                {field.note && (
                  <p className="mt-0.5 line-clamp-2 break-words text-[10px] leading-4 text-muted-foreground/85">{field.note}</p>
                )}
              </li>
            ))}
          </ul>
        </section>
      ))}
    </ChatDiagramFrame>
  )
}
