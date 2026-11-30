import type { TeamOverview } from '../../products/work/TeamOverview'
import type { TeamNeed } from '../../products/work/TeamActivity'
import type { TeamPanelEvent } from '../../products/work/TeamPanel'
import type { TeamPairRequest, TeamPairState, WorkContext } from '../../products/work/teamApi'
import type { AvatarFields } from '../ui/Avatar'
export type TeamLiveAgent = AvatarFields & { purpose?:string;examples?:string[];you?:boolean;device?:string;mac_name?:string;cli?: string; engine?: string; typing?: boolean; last_message?: string; last_message_at?: string; private?: boolean; can_fork?: boolean; can_pair_write?: boolean; pair?: TeamPairState; pair_scope?: string; pair_names?: string[]; pair_expires_at?: string; online?: boolean; place?: string; watch_key?: string; presence_count?: number; id: string; owner_id: string; tab: string; chat_key: string; name: string; person: string; label: string; activity: string; doing?: string; waiting?: string; work_context?: WorkContext }
export type TeamLivePerson = AvatarFields & { you?:boolean;device?:string;mac_name?:string; user_id: string; name: string; online: boolean; line: string }
/** One Crew's Team, as the server words it for the viewer; own identity/device metadata is owner-only. The Monitor's Team view
 * gathers these from every Crew in the person's menu; the left menu shows only the person's own agents (PLAT-746-926). */
export type TeamMonitorWork = { working:number;label?:string;last_worked_at?:string;last_worked_label?:string }
export type TeamLiveView = { work?:TeamMonitorWork; overview?:TeamOverview; project_id?:string;local_project_id?:string;connection?:string;name?:string;needs?:TeamNeed[];pair_requests?:TeamPairRequest[];recent?:TeamPanelEvent|null; network?: string; network_id?: string; agents: TeamLiveAgent[]; idle: TeamLiveAgent[]; people?: TeamLivePerson[]; summary: string }
