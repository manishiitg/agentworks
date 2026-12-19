import { useEffect, useId, useState, type ReactNode } from 'react'
import { Plus } from 'lucide-react'
import type { CrewFunction } from '../../api/crewFunctions'
import type { TeamTabAgent } from './teamApi'

// The server refuses a longer line (whenOthersAskMaxRunes).
const RULE_MAX = 1000

type Person = { user_id: string; name: string }
type PersonLine = NonNullable<TeamTabAgent['when_asks']>[number]

/** One line the person writes and saves. A failed save keeps the text. */
function RuleText({ label, value, placeholder, disabled, readOnly, autoFocus, onSave, onCancel }: {
  label: string
  value: string
  placeholder: string
  disabled: boolean
  readOnly: boolean
  autoFocus?: boolean
  onSave: (text: string) => Promise<boolean>
  onCancel?: () => void
}) {
  const id = useId()
  const [saved, setSaved] = useState(value)
  const [draft, setDraft] = useState(value)
  useEffect(() => {
    // A change saved elsewhere replaces the text, never what is being typed here.
    setDraft(current => current === saved ? value : current)
    setSaved(value)
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only a new server value matters
  }, [value])
  const changed = draft.trim() !== saved.trim()
  return (
    <div>
      <label htmlFor={id} className="block font-medium">{label}</label>
      <textarea
        id={id}
        value={draft}
        data-unsaved={changed || undefined}
        rows={Math.min(6, Math.max(2, draft.split('\n').length))}
        maxLength={RULE_MAX}
        placeholder={readOnly ? 'Nothing set' : placeholder}
        readOnly={readOnly}
        disabled={disabled}
        autoFocus={autoFocus}
        onChange={event => setDraft(event.target.value)}
        className="mt-1 block w-full resize-y rounded-lg border border-border bg-background px-2.5 py-2 text-xs outline-none placeholder:text-muted-foreground focus:border-primary disabled:opacity-60"
      />
      {!readOnly && (changed || onCancel) && (
        <div className="mt-1.5 flex gap-3">
          <button
            type="button"
            disabled={disabled || !changed}
            className="font-medium text-primary hover:underline disabled:opacity-50"
            onClick={async () => {
              const text = draft.trim()
              if (!await onSave(text)) return
              setSaved(text)
              setDraft(text)
            }}
          >
            {changed && !draft.trim() ? 'Remove' : 'Save'}
          </button>
          <button
            type="button"
            disabled={disabled}
            className="text-muted-foreground hover:underline"
            onClick={() => { setDraft(saved); onCancel?.() }}
          >
            Cancel
          </button>
        </div>
      )}
    </div>
  )
}

/** The functions other people can run on this agent. */
export function AgentFunctionList({ functions }: { functions: CrewFunction[] }) {
  return <>
    {functions.map(fn => {
      const inputs = Object.keys(fn.input_schema?.properties || {})
      return (
        <div key={fn.name} className="mb-1.5 flex justify-between gap-2 rounded-lg border border-border px-2.5 py-1.5">
          <span className="truncate font-medium" title={fn.description}>{fn.name}</span>
          {inputs.length > 0 && <span className="truncate text-muted-foreground">input: {inputs.join(', ')}</span>}
        </div>
      )
    })}
  </>
}

/**
 * Share › Permissions (owner, 19 Dec, #9057): what this agent may do for the people People and Places let in. The
 * server keeps each rule on the agent's Team record; functions show for an online agent only.
 */
export function SharePermissionsPanel({
  agentName, people, general, personLines, questions, questionRules, functions, functionsFailed, online, canChange, fixedLine, busy, onSave, onChangeQuestions, onWrite,
}: {
  agentName: string
  /** Everyone who can have a line of their own: teammates and people this agent is shared with. */
  people: Person[]
  general: string
  personLines: PersonLine[]
  questions: string[]
  questionRules: ReactNode
  functions: CrewFunction[]
  functionsFailed: boolean
  online: boolean
  canChange: boolean
  fixedLine?: string
  busy: boolean
  onSave: (body: { when_others_ask?: string; when_asks?: Record<string, string> }) => Promise<boolean>
  onChangeQuestions: () => void
  /** The agent writes the first version from its own work. */
  onWrite: () => void
}) {
  const [adding, setAdding] = useState('')
  const withLine = new Set(personLines.map(line => line.user_id))
  const others = people.filter(person => !withLine.has(person.user_id))
  const added = others.find(person => person.user_id === adding)
  const listed = questions.map(question => question.trim()).filter(Boolean)
  const placeholder = 'For example: read and draft only, no code changes'

  return (
    <section aria-label={`Permissions for ${agentName}`} className="flex flex-col gap-4 pb-1 text-xs text-foreground">
      <p className="text-muted-foreground">What {agentName} may do when someone else uses it. It follows these as instructions.</p>
      {!canChange && <p className="text-muted-foreground">{fixedLine || 'Only the owner can change these.'}</p>}

      <div>
        {canChange && !general.trim() && (
          <button type="button" disabled={busy} className="float-right font-medium text-primary hover:underline disabled:opacity-50" onClick={onWrite}>
            Write it for me
          </button>
        )}
        <RuleText
          label="When others ask"
          value={general}
          placeholder={placeholder}
          disabled={busy}
          readOnly={!canChange}
          onSave={text => onSave({ when_others_ask: text })}
        />
        <p className="mt-1 text-[11px] text-muted-foreground">
          For everyone who asks it, including from places like Slack. People who can collaborate in this chat are not limited by it.
        </p>
      </div>

      <div className="border-t border-border pt-3">
        <h3 className="font-semibold">For one person</h3>
        <p className="mb-2 mt-0.5 text-[11px] text-muted-foreground">Added to the rule above when that person uses it.</p>
        <div className="flex flex-col gap-3">
          {personLines.map(line => (
            <RuleText
              key={line.user_id}
              label={`When ${line.name} asks`}
              value={line.line}
              placeholder={placeholder}
              disabled={busy}
              readOnly={!canChange}
              onSave={text => onSave({ when_asks: { [line.user_id]: text } })}
            />
          ))}
          {canChange && added && (
            <RuleText
              key={added.user_id}
              label={`When ${added.name} asks`}
              value=""
              placeholder={placeholder}
              disabled={busy}
              readOnly={false}
              autoFocus
              onSave={async text => {
                const ok = await onSave({ when_asks: { [added.user_id]: text } })
                if (ok) setAdding('')
                return ok
              }}
              onCancel={() => setAdding('')}
            />
          )}
          {canChange && !added && others.length > 0 && (
            <label className="inline-flex w-fit items-center gap-1.5 font-medium text-primary">
              <Plus aria-hidden="true" className="size-3.5" />
              <select
                aria-label="Add a person"
                value=""
                disabled={busy}
                onChange={event => setAdding(event.target.value)}
                className="max-w-56 cursor-pointer rounded bg-transparent py-1 font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50"
              >
                <option value="">Add a person</option>
                {others.map(person => <option key={person.user_id} value={person.user_id}>{person.name}</option>)}
              </select>
            </label>
          )}
          {personLines.length === 0 && others.length === 0 && (
            <p className="text-muted-foreground">Share it with someone in People first.</p>
          )}
        </div>
      </div>

      <div className="border-t border-border pt-3">
        <h3 className="font-semibold">Questions people can ask</h3>
        {listed.length > 0 && (
          <ul className="mt-1.5 list-disc space-y-0.5 pl-4">
            {listed.map(question => <li key={question}>{question}</li>)}
          </ul>
        )}
        {canChange && questionRules}
        {canChange && listed.length > 0 && (
          <button type="button" disabled={busy} className="mt-1 font-medium text-primary hover:underline" onClick={onChangeQuestions}>
            Change questions in chat
          </button>
        )}
      </div>

      {online && (
        <div className="border-t border-border pt-3">
          <h3 className="font-semibold">Functions people can run</h3>
          <p className="mb-2 mt-0.5 text-[11px] text-muted-foreground">
            {functionsFailed
              ? 'Could not load the functions. Reopen Share to try again.'
              : functions.length > 0
                ? 'Others can run only these. To add or remove one, ask this agent in chat.'
                : 'None yet. To add one, ask this agent in chat.'}
          </p>
          <AgentFunctionList functions={functions} />
        </div>
      )}
    </section>
  )
}
