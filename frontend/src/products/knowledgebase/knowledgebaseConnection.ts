import { createContext, useContext } from 'react'

/** Optional remote connection ID when Brain is embedded on Mac for a connected network (#8766). */
export const KnowledgebaseConnectionContext = createContext<string | undefined>(undefined)

export function useKnowledgebaseConnection(): string | undefined {
  return useContext(KnowledgebaseConnectionContext)
}
