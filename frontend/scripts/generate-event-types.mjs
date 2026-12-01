import { mkdir, readFile, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { compileFromFile } from 'json-schema-to-typescript'

const scriptDir = path.dirname(fileURLToPath(import.meta.url))
const frontendDir = path.resolve(scriptDir, '..')
const checkOnly = process.argv.includes('--check')

const manifest = JSON.parse(await readFile(path.resolve(scriptDir, 'schema-jobs.json'), 'utf8'))
const drifted = []

for (const entry of manifest) {
  const schemaPath = path.resolve(frontendDir, entry.schemaPath)
  const outputPath = path.resolve(frontendDir, entry.outputPath)
  const output = await compileFromFile(schemaPath)
  const rel = path.relative(frontendDir, outputPath)
  if (checkOnly) {
    let existing = ''
    try {
      existing = await readFile(outputPath, 'utf8')
    } catch {
      existing = ''
    }
    if (existing !== output) {
      drifted.push(rel)
    }
    continue
  }
  await mkdir(path.dirname(outputPath), { recursive: true })
  await writeFile(outputPath, output)
  console.log(`Generated ${rel}`)
}

if (checkOnly) {
  if (drifted.length > 0) {
    console.error('Generated TypeScript schema drift detected in:')
    for (const rel of drifted) {
      console.error(`  - frontend/${rel}`)
    }
    console.error('Run `cd frontend && npm run types:generate` and commit the updated files.')
    process.exit(1)
  }
  console.log(`All ${manifest.length} generated TypeScript schema files are in sync.`)
}
