import { expect, it } from 'vitest'
import { artifactCommentsMessage } from './artifactCommentsMessage'

// #7183: comments sent from an Artifact showed their IDs and the agent's instructions in the chat.
it('shows the comments without what only the agent needs', () => {
  const sent = '2 comments on “Launch plan”\n\n> We start on 7 October\nMake it the 14th\nAsha: I agree\n\nAdd a budget\n\n⚙️ For the agent: these are comments Sam left on the Artifact with dashboard_id launch:\n1. comment_id c-1\n2. comment_id c-2\n\n⚙️ Turn context: Current local time: 15:30'
  expect(artifactCommentsMessage(sent)).toEqual({
    title: 'Launch plan',
    comments: [{ quote: 'We start on 7 October', text: 'Make it the 14th\nAsha: I agree' }, { quote: '', text: 'Add a budget' }],
  })
  expect(artifactCommentsMessage('Comment on “Launch plan”\n\nAdd a budget')).toBeNull()
})
