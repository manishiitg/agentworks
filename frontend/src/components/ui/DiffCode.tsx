import type React from 'react'
import SyntaxHighlighter from 'react-syntax-highlighter/dist/esm/prism'
import { oneDark, oneLight } from 'react-syntax-highlighter/dist/esm/styles/prism'

// One diff line's code, highlighted inline with no background of its own, so the
// row's added/removed tint shows through. Loaded lazily with the highlighter.
export default function DiffCode({ text, language, isDark }: { text: string; language: string; isDark: boolean }) {
  return <SyntaxHighlighter
    language={language}
    style={(isDark ? oneDark : oneLight) as { [key: string]: React.CSSProperties }}
    PreTag="span"
    CodeTag="span"
    // The theme's pre style and the highlighter's code tag both say white-space: pre;
    // keep the diff's wrapping on both or a long line spills into the other column
    // in side-by-side view.
    customStyle={{ background: 'transparent', padding: 0, margin: 0, display: 'inline', fontSize: 'inherit', lineHeight: 'inherit', whiteSpace: 'pre-wrap', wordBreak: 'normal', overflowWrap: 'anywhere' }}
    codeTagProps={{ style: { background: 'transparent', fontSize: 'inherit', lineHeight: 'inherit', fontFamily: 'inherit', whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' } }}
  >{text}</SyntaxHighlighter>
}
