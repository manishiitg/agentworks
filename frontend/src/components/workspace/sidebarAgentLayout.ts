// Shared by the current Crew and the other expanded Crews: same density,
// with larger touch targets in the phone drawer. Flush left under the muted
// project heading, differentiated by typography (#4438).
export const sidebarAgentListClass = 'mt-0.5 mb-2 space-y-px pb-1'
export const sidebarAgentRowClass = 'flex h-[30px] w-full min-w-0 items-center rounded-md pl-2 pr-7 text-left text-[13.5px] leading-5 max-md:min-h-10'
// Nested sub-chats sit visually behind their parent row (#6103): slightly smaller, quieter height and typography.
export const sidebarNestedAgentRowClass = 'flex h-[26px] w-full min-w-0 items-center rounded-md pl-2 pr-7 text-left text-[12.5px] leading-[18px] max-md:min-h-9'
// Clear yet calm selected-row highlight (#6184): soft primary tint + thin left accent bar (rendered inside the row).
export const sidebarSelectedRowClass = 'relative bg-primary/[0.12] font-semibold text-foreground'
export const sidebarContainsActiveRowClass = 'relative bg-primary/[0.08] font-medium text-foreground'
// A group is a small heading inside its project, smaller than the agent rows
// (#3369). Its own size: the row's text-[13px] would win over an appended one.
export const sidebarGroupHeaderClass = 'flex h-6 w-full min-w-0 items-center gap-1.5 rounded-md pl-2 pr-7 text-left text-[11px] font-medium uppercase leading-4 tracking-wide text-muted-foreground/80 hover:bg-muted hover:text-foreground max-md:min-h-10'
export const sidebarAgentDisclosureClass = 'mt-1 flex h-7 w-full items-center gap-1.5 rounded-md px-2 text-left text-xs text-muted-foreground/80 hover:bg-muted hover:text-foreground max-md:min-h-10'
