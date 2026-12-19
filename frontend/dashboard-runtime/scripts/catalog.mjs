import { readFile, writeFile } from 'node:fs/promises'
import { catalogDocument, components } from '../catalog.mjs'
import { platformExports } from '../src/exports.ts'

// The names each runtime module exports, as the production runtime has them: the server refuses any other import.
async function runtimeExports() {
  process.env.NODE_ENV = 'production'
  const modules = { '@agentworks/dashboard': [...Object.keys(components), ...platformExports] }
  for (const name of ['react', 'react-dom', 'react-dom/client', 'react/jsx-runtime', 'react/jsx-dev-runtime', 'recharts']) {
    const loaded = await import(name)
    modules[name] = Object.keys(loaded.default ?? loaded)
  }
  for (const name in modules) modules[name] = modules[name].filter(key => key !== 'default' && /^[A-Za-z_$][\w$]*$/.test(key)).sort()
  return modules
}

const outputs = {
  'components-catalog.json': JSON.stringify(catalogDocument(), null, 2) + '\n',
  'runtime-exports.json': JSON.stringify(await runtimeExports(), null, 1) + '\n',
}
for (const [name, body] of Object.entries(outputs)) {
  const output = new URL('../../../workspace/dashboards/' + name, import.meta.url)
  if (process.argv.includes('--check')) {
    if (await readFile(output, 'utf8') !== body) throw Error(name + ' differs from the shared TSX runtime; run `npm run catalog` in frontend/dashboard-runtime before releasing.')
  } else await writeFile(output, body)
}
