import { createContext } from 'react'

// The explicit join dialog takes precedence over the empty-chat welcome underneath.
export const JoiningTeamProject = createContext<string | undefined>(undefined)
