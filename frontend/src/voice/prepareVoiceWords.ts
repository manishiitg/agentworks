import { openTeamSetupChat } from '../products/work/teamSetupChat'

// Prepare with agent (#7978): a new "Voice words" chat in the project where an
// agent proposes the names and terms dictation gets wrong. Nothing is saved
// until the person says which to keep; the agent saves with the
// voice_vocabulary tool.
export const PREPARE_VOICE_WORDS_PROMPT = `Prepare my voice words for this project.

Find the names and terms speech-to-text is likely to misspell here: Team people and agent names, product, repository and module names, words from the README, GLOSSARY and AGENTS files, and words from recent chats in this project. Only names, coined words, acronyms and mixed-case terms, never ordinary English. For each one, write 1 to 5 ways dictation might spell it (sounds-likes). First check what is already saved with the voice_vocabulary tool (voice_op=list; elsewhere settings action=voice_vocabulary) and skip those.

Show me the list as a checklist: word, sounds-likes, where you found it, and mark the ones you are unsure of. Then wait for me to say which to keep and where to save them: Just me (the default) or This project. Save only after I confirm, with voice_vocabulary voice_op=add source=prepare.`

export function openPrepareVoiceWords(projectId: string) {
  return openTeamSetupChat(projectId, PREPARE_VOICE_WORDS_PROMPT, 'voice_words_prepare', 'Voice words')
}
