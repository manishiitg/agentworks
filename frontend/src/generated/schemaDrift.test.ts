// @vitest-environment node
import { readFileSync } from 'node:fs'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { compileFromFile } from 'json-schema-to-typescript'
import { describe, expect, it } from 'vitest'

const here = path.dirname(fileURLToPath(import.meta.url))
const frontendDir = path.resolve(here, '../..')

type SchemaJob = {
  name: string
  kind: 'events' | 'api'
  schemaPath: string
  outputPath: string
}

const manifest = JSON.parse(
  readFileSync(path.resolve(frontendDir, 'scripts/schema-jobs.json'), 'utf8'),
) as SchemaJob[]
const apiJobs = manifest.filter(job => job.kind === 'api')

describe('generated API contract types match committed JSON Schemas', () => {
  for (const job of apiJobs) {
    it(`${job.name}.ts matches ${job.name}.schema.json`, async () => {
      const schemaPath = path.resolve(frontendDir, job.schemaPath)
      const outputPath = path.resolve(frontendDir, job.outputPath)
      const generated = await compileFromFile(schemaPath)
      const committed = await readFile(outputPath, 'utf8')
      if (committed !== generated) {
        throw new Error(
          `Schema drift in frontend/${path.relative(frontendDir, outputPath)}. ` +
            'Run `cd frontend && npm run types:generate`.\n' +
            `--- GENERATED ${job.name}.ts ---\n${generated}--- END ---`,
        )
      }
      expect(committed).toBe(generated)
    })
  }
})
