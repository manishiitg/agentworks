// @vitest-environment happy-dom
import { expect, it } from 'vitest'
import { revealCommentPanel, expandCommentDetails, elementCommentPlace, findCommentPlace, wordsCommentPlace } from './pageComments'

const show = (html: string) => { document.body.innerHTML = html }
const words = (selector: string, from: number, to: number) => {
  const node = document.querySelector(selector)!.firstChild!, range = document.createRange()
  range.setStart(node, from); range.setEnd(node, to)
  return wordsCommentPlace(document, range)!
}
const at = (place: ReturnType<typeof elementCommentPlace>) => {
  const found = findCommentPlace(document, place)
  return found && (found instanceof Element ? `<${found.id}>` : found.toString())
}

// #7168: a comment stays on its part when the agent saves a new version, and says so when the part is gone.
it('finds a commented part again in a new version of the page', () => {
  show('<h1>Launch</h1><p id="a">We start on 7 October. The office opens on 7 October.</p><p id="b">Book a demo</p><p id="c">Contact us</p>')
  const second = words('#a', 43, 52), button = elementCommentPlace(document, document.querySelector('#b')!)
  expect(at(second)).toBe('7 October')

  // New parts above it: the same words, the second of the two.
  show('<h1>Launch</h1><ul><li>Draft</li></ul><p id="a">We start on 7 October. The office opens on 7 October.</p><p id="b">Book a demo</p><p id="c">Contact us</p>')
  const found = findCommentPlace(document, second) as Range
  expect(found.startOffset).toBe(43)
  expect(at(button)).toBe('<b>')

  // Its words changed, as asked.
  show('<h1>Launch</h1><p id="a">We start on 14 October.</p><p id="b">Try it free</p><p id="c">Contact us</p>')
  expect(at(button)).toBe('<b>')
  expect(at(second)).toBe('<a>')

  // Removed: the next part moved up into its place.
  show('<h1>Launch</h1><p id="a">We start on 14 October.</p><p id="c">Contact us</p>')
  expect(at(button)).toBeNull()
})

// #8097: punctuation inside a card and a pin in its padding both need the card.
it('keeps the visible card context without adjacent private messages', async () => {
  const { pinContext } = await import('./commentContext')
  show('<article>Review <span>:</span> launch? <button>Reply</button><div data-private>secret text</div></article>')
  const article = document.querySelector('article')!
  for (const el of [article, ...Array.from(article.querySelectorAll('*'))]) {
    Object.defineProperty(el, 'getClientRects', { value: () => [new DOMRect(0,0,100,50)] })
  }
  for (const el of [article, article.querySelector('span')!, document.documentElement]) {
    const pin = pinContext(el, 12, 20)
    expect(pin.context).toContain('Review : launch? Reply')
    expect(pin.context).not.toContain('secret text')
    expect(pin.x).toBe(12)
  }
})

it('does not move an old colon onto unrelated prose when the panel disappears (#8097)', () => {
  show('<div>Needs your approval<span>:</span> today</div><aside>Elsewhere: details</aside>')
  const pin = words('span', 0, 1)
  delete pin.scope
  expect(at(pin)).toBe(':')
  show('<div>Other section<span>:</span> notes</div><aside>Elsewhere: details</aside>')
  expect(at(pin)).toBeNull()
})

it('scopes reused buttons and selected words to the original active tab', () => {
  const panel = (tab: string) => show(`<div id="panel"><div role="tablist"><button class="on" data-tab="${tab}">Tab</button></div><button id="go">Open</button></div>`)
  panel('first')
  const pin = elementCommentPlace(document, document.querySelector('#go')!)
  const selected = words('#go',0,4)
  panel('next')
  expect(at(pin)).toBeNull()
  expect(at(selected)).toBeNull()
  panel('first')
  expect(at(pin)).toBe('<go>')
  expect(at(selected)).toBe('Open')
})

// #8123: a tab can unmount its content and render it again with the disclosure closed.
it('restores the pinned tab and opens details without clicking the pinned action', () => {
  show('<div role="tablist"><button data-tab="a" class="on">A</button><button data-tab="b">B</button></div><main></main>')
  const [a, b] = document.querySelectorAll('button')
  const content = document.querySelector('main')!
  let clicks = 0
  a.onclick = () => {
    a.className = 'on'
    b.className = ''
    content.innerHTML = '<details><summary>Section</summary><button id="go">Save</button></details>'
    content.querySelector('button')!.onclick = () => { clicks++ }
  }
  a.click()
  content.querySelector('details')!.open = true
  const pin = elementCommentPlace(document, content.querySelector('button')!)
  content.replaceChildren()
  b.className = 'on'
  a.className = ''
  expect(at(pin)).toBeNull()
  revealCommentPanel(document, pin)
  expandCommentDetails(document, pin)
  expect(content.querySelector('details')?.open).toBe(true)
  expect(at(pin)).toBe('<go>')
  expect(clicks).toBe(0)
})
