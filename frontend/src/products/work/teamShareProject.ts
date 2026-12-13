// A web server may call its own workspace 'local'. It is not a desktop source.
export function localShareSource(localRuntime: boolean, connection?: string | null) {
  return localRuntime && (!connection || connection === 'local')
}

type Project = { id: string; name: string }
type Choices = { projects?: Project[]; blocked?: string[] }

// Only review the server's sole eligible destination. Publication always
// requires the person to submit that review with its own key.
export async function reviewTeamProject<T extends Choices>(
  project: string, kind: 'app' | 'workflow', review: T,
  load: (id: string) => Promise<{ data: T }>, select: (id: string) => void,
): Promise<T> {
  const projects = review.projects?.filter(p => !review.blocked?.includes(p.id)) ?? []
  console.info('[APP_PUBLISH] event=team_destination', {
    project, kind, count: projects.length, selected: projects.length === 1 ? projects[0].id : undefined,
    reason: !projects.length ? 'no_online_project' : projects.length === 1 ? 'single_project' : 'choose_project',
  })
  if (projects.length === 1) {
    select(projects[0].id)
    return { ...(await load(projects[0].id)).data, projects }
  }
  return { ...review, projects }
}
