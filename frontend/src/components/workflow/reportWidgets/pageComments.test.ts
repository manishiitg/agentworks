// @vitest-environment happy-dom
import { expect, it } from 'vitest'
import { elementCommentPlace, findCommentPlace, wordsCommentPlace } from './pageComments'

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
