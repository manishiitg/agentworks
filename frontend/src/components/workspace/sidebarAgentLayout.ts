// Shared by the current Crew and the other expanded Crews: same density,
// with larger touch targets in the phone drawer. Flush left under the muted
// project heading, differentiated by typography (#4438).
export const sidebarAgentListClass = 'mt-0.5 mb-2 space-y-px pb-1'
export const sidebarRowRadiusClass = 'rounded-[var(--aw-row-radius,0.375rem)]'
export const sidebarHoverRowClass = 'hover:[background-color:var(--aw-row-hover-bg,hsl(var(--muted)))]'
export const sidebarAgentRowClass = 'flex h-[30px] w-full min-w-0 items-center rounded-[var(--aw-row-radius,0.375rem)] pl-2 pr-7 text-left text-[13.5px] leading-5 max-md:min-h-11 max-md:rounded-xl max-md:text-[14.5px]'
// Nested sub-chats sit visually behind their parent row (#6103): slightly smaller, quieter height and typography.
export const sidebarNestedAgentRowClass = 'flex h-[26px] w-full min-w-0 items-center rounded-[var(--aw-row-radius,0.375rem)] pl-2 pr-7 text-left text-[12.5px] leading-[18px] max-md:min-h-10 max-md:rounded-xl max-md:text-[13.5px]'
// Clear yet calm monochrome selected-row highlight (#6184) wired through --aw-row-active-* tokens (#9139).
export const sidebarSelectedRowClass = '[background-color:var(--aw-row-active-bg,hsl(var(--card)))] font-medium text-foreground [box-shadow:var(--aw-row-active-ring)]'
export const sidebarContainsActiveRowClass = 'bg-card/70 font-medium text-foreground ring-1 ring-inset ring-border/50'
// A group is a small heading inside its project, smaller than the agent rows
// (#3369). Its own size: the row's text-[13px] would win over an appended one.
export const sidebarGroupHeaderClass = 'flex h-6 w-full min-w-0 items-center gap-1.5 rounded-md pl-2 pr-7 text-left text-[11px] font-medium uppercase leading-4 tracking-wide text-muted-foreground/80 hover:bg-muted hover:text-foreground max-md:min-h-10 max-md:text-xs'
export const sidebarAgentDisclosureClass = 'mt-1 flex h-7 w-full items-center gap-1.5 rounded-md px-2 text-left text-xs text-muted-foreground/80 hover:bg-muted hover:text-foreground max-md:min-h-11 max-md:text-sm'
export const menuItem = 'flex w-full items-center gap-2 rounded-md px-2 py-1 text-left text-xs max-md:min-h-10 max-md:text-sm hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
export const nameInput = 'w-full min-w-0 rounded-md border border-primary bg-background px-2 py-1 text-xs max-md:text-base'
