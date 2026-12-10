/**
 * Shared stable `data-testid` constants for AgentWorks UI.
 *
 * Kept in production builds so browser agents, screenshot captures, and QA tests
 * can target controls reliably without relying on visible copy or layout position.
 *
 * Conventions:
 * - kebab-case `area-thing` or `area-thing-action`
 * - List rows share one test ID plus `data-id` holding the stable identifier (never display text/emails)
 * - State exposed via `data-state`, `data-selected`, `data-status`, `data-disabled`
 */
export const TID = {
  // P1. Composer and model setup
  COMPOSER_INPUT: 'composer-input',
  COMPOSER_SEND: 'composer-send',
  COMPOSER_STOP: 'composer-stop',
  COMPOSER_ATTACH: 'composer-attach',
  COMPOSER_MODEL_CHIP: 'composer-model-chip',
  COMPOSER_EFFORT_CHIP: 'composer-effort-chip',
  COMPOSER_MODE_CHIP: 'composer-mode-chip',
  COMPOSER_CONTEXT: 'composer-context',

  MODEL_SETUP_MENU: 'model-setup-menu',
  MODEL_SETUP_MODEL: 'model-setup-model',
  MODEL_SETUP_CLI: 'model-setup-cli',
  MODEL_SETUP_ACCOUNT: 'model-setup-account',
  MODEL_SETUP_DISPLAY: 'model-setup-display',
  MODEL_SETUP_SLASH: 'model-setup-slash',
  MODEL_SETUP_ACCOUNTS_PAGE: 'model-setup-accounts-page',

  MODEL_OPTION: 'model-option',
  CLI_OPTION: 'cli-option',
  ACCOUNT_OPTION: 'account-option',

  MODEL_SWITCH_PANEL: 'model-switch-panel',
  MODEL_SWITCH_CLI: 'model-switch-cli',
  MODEL_SWITCH_ACCOUNT: 'model-switch-account',
  MODEL_SWITCH_MODEL: 'model-switch-model',
  MODEL_SWITCH_EFFORT: 'model-switch-effort',
  MODEL_SWITCH_CONFIRM: 'model-switch-confirm',
  MODEL_SWITCH_CANCEL: 'model-switch-cancel',
  MODEL_SWITCH_QUEUED: 'model-switch-queued',
  MODEL_SWITCH_DIVIDER: 'model-switch-divider',

  SLASH_MENU: 'slash-menu',
  SLASH_OPTION: 'slash-option',

  // P2. Chat thread
  CHAT_MESSAGES: 'chat-messages',
  CHAT_MESSAGE: 'chat-message',
  AGENT_RUN_STATUS: 'agent-run-status',
  CHAT_ERROR_CARD: 'chat-error-card',
  REPLY_FILE_CHANGES: 'reply-file-changes',
  REPLY_SIMPLIFY: 'reply-simplify',
  REPLY_REVIEW: 'reply-review',
  NEXT_STEPS_CARD: 'next-steps-card',
  NEXT_STEPS_OPTION: 'next-steps-option',
  SECOND_OPINION_PANEL: 'second-opinion-panel',
  SECOND_OPINION_FOCUS: 'second-opinion-focus',
  SECOND_OPINION_OPTION: 'second-opinion-option',
  LIMIT_RECOVERY_NOTICE: 'limit-recovery-notice',
  LIMIT_RECOVERY_CONTINUE: 'limit-recovery-continue',
  LIMIT_RECOVERY_OTHER: 'limit-recovery-other',
  LIMITS_PANEL: 'limits-panel',
  LIMITS_ACCOUNT_ROW: 'limits-account-row',
  STRANDED_MESSAGE_CONTROLS: 'stranded-message-controls',
  STRANDED_MESSAGE_RESEND: 'stranded-message-resend',
  STRANDED_MESSAGE_EDIT: 'stranded-message-edit',
  STRANDED_MESSAGE_REMOVE: 'stranded-message-remove',
  STRANDED_MESSAGE_NOTICE: 'stranded-message-notice',
  CHAT_TURN_RAIL: 'chat-turn-rail',
  CHAT_TURN_RAIL_TICK: 'chat-turn-rail-tick',
  CHAT_TURN_RAIL_OLDER: 'chat-turn-rail-older',
  CHAT_TURN_RAIL_POPOVER: 'chat-turn-rail-popover',
  CHAT_TURN_RAIL_SAVE: 'chat-turn-rail-save',
  CHAT_TURN_RAIL_FORK: 'chat-turn-rail-fork',
  CHAT_MESSAGE_FORK: 'chat-message-fork',
  CHAT_MESSAGE_SAVE: 'chat-message-save',

  // P3. Project header, agents and Add agent
  BREADCRUMB_PROJECT: 'breadcrumb-project',
  BREADCRUMB_AGENT: 'breadcrumb-agent',
  AGENT_NEW: 'agent-new',
  ADD_AGENT_DIALOG: 'add-agent-dialog',
  AGENT_PLACES: 'agent-places',
  AGENT_PLACE: 'agent-place',
  USE_MINE_CARD: 'use-mine-card',
  AGENT_START_NAME: 'agent-start-name',
  AGENT_START_FORK: 'agent-start-fork',
  AGENT_START_IMPORT: 'agent-start-import',
  AGENT_START_SETUP: 'agent-start-setup',
  AGENT_RENAME_INPUT: 'agent-rename-input',
  FORK_AGENT_OPTION: 'fork-agent-option',
  LOCAL_CHAT_PICKER: 'local-chat-picker',
  LOCAL_CHAT_ROW: 'local-chat-row',
  ADD_AGENT_NAME_INPUT: 'add-agent-name-input',
  ADD_AGENT_CREATE: 'add-agent-create',
  ADD_AGENT_CANCEL: 'add-agent-cancel',
  NEW_PROJECT_INPUT: 'new-project-input',
  NEW_PROJECT_FOLDER: 'new-project-folder',
  NEW_PROJECT_LOCATION: 'new-project-location',
  NEW_PROJECT_SEND: 'new-project-send',
  AGENT_TAB: 'agent-tab',

  // P4. Sidebar
  SIDEBAR_NEW_PROJECT: 'sidebar-new-project',
  SIDEBAR_SEARCH: 'sidebar-search',
  SIDEBAR_SCHEDULES: 'sidebar-schedules',
  SIDEBAR_PROJECT: 'sidebar-project',
  SIDEBAR_PROJECT_TOGGLE: 'sidebar-project-toggle',
  SIDEBAR_PROJECT_ACTIONS: 'sidebar-project-actions',
  SIDEBAR_SECTION: 'sidebar-section',
  SIDEBAR_AGENT: 'sidebar-agent',
  SIDEBAR_THREADS_TOGGLE: 'sidebar-threads-toggle',
  SIDEBAR_UPDATE_PILL: 'sidebar-update-pill',
  SIDEBAR_UPDATE_ROW: 'sidebar-update-row',

  // P5. Right panel and Team
  CONTEXT_PANEL: 'context-panel',
  CONTEXT_BACKUP: 'context-backup',
  CONTEXT_ACTIVITY: 'context-activity',
  CONTEXT_CONNECTIONS: 'context-connections',
  CONTEXT_AUTOMATIONS: 'context-automations',
  CONTEXT_TEAM: 'context-team',
  CONTEXT_REMOTE: 'context-remote',
  CONTEXT_ARTIFACTS: 'context-artifacts',
  CONTEXT_MORE: 'context-more',
  CONTEXT_FILES: 'context-files',
  CONTEXT_TERMINAL: 'context-terminal',
  CODE_PANE_TAB: 'code-pane-tab',
  CONTEXT_TOOLS_STRIP: 'context-tools-strip',
  CONTEXT_USAGE: 'context-usage',
  CONTEXT_ALL_TOOLS: 'context-all-tools',
  CONTEXT_FULL_MENU: 'context-full-menu',

  TEAM_START: 'team-start',
  TEAM_PANEL: 'team-panel',
  TEAM_MEMBER: 'team-member',
  TEAM_AGENT: 'team-agent',
  TEAM_ASK_INPUT: 'team-ask-input',
  TEAM_ASK_SEND: 'team-ask-send',
  TEAM_ASK_ANSWER: 'team-ask-answer',
  AGENT_SHARING_SELECT: 'agent-sharing-select',
  AGENT_SHARING_OPTION: 'agent-sharing-option',
  TEAM_FORK_TO_MAC: 'team-fork-to-mac',
  TEAM_KIT: 'team-kit',
  TEAM_KIT_STEP: 'team-kit-step',

  NEEDS_YOU_TRAY: 'needs-you-tray',
  NEEDS_YOU_CARD: 'needs-you-card',
  NEEDS_YOU_APPROVE: 'needs-you-approve',
  NEEDS_YOU_CHANGES: 'needs-you-changes',
  NEEDS_YOU_ASK_AGENT: 'needs-you-ask-agent',

  TEAM_MONITOR: 'team-monitor',
  WORK_MONITOR: 'work-monitor',

  CHAT_JOIN: 'chat-join',
  CHAT_PRESENCE: 'chat-presence',

  // P6. Other pages
  AI_ACCOUNTS_PAGE: 'ai-accounts-page',
  AI_ACCOUNT_ROW: 'ai-account-row',
  COSTS_PAGE: 'costs-page',
  SCHEDULES_PAGE: 'schedules-page',
  SCHEDULE_ROW: 'schedule-row',
  BROWSER_PANEL: 'browser-panel',
  PROCESS_MONITOR: 'process-monitor',
  PROCESS_ROW: 'process-row',
  PROJECT_TASKS: 'project-tasks',
  PROJECT_TASK: 'project-task',
} as const

export type TestId = (typeof TID)[keyof typeof TID]
