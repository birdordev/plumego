import { LoginPage } from '../features/session/login/LoginPage'
import { projectPath } from '../features/session/project'
import { DetailDialog } from '../shared/detail/DetailDialog'
import { AuthenticatedWorkspace } from './workspace/AuthenticatedWorkspace'
import { TenantWorkspace } from './workspace/TenantWorkspace'
import { useConsoleWorkspace } from './workspace/useConsoleWorkspace'
import { useWorkspacePreferences } from './workspace/useWorkspacePreferences'

export function App() {
  const { session, tenantProfile, notice, restoring, login, ...workspace } = useConsoleWorkspace()
  const preferences = useWorkspacePreferences()
  return <>
    <LoginPage hidden={Boolean(session || tenantProfile)} restoring={restoring || workspace.ending} notice={notice} onLogin={login} />
    {session ? <AuthenticatedWorkspace key={projectPath(session)} session={session} {...workspace} {...preferences} /> : null}
    {tenantProfile ? <TenantWorkspace key={tenantProfile.tenant} profile={tenantProfile} {...workspace} /> : null}
    <DetailDialog />
  </>
}
