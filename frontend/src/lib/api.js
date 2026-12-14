// Re-export the generated Wails bindings under service-shaped namespaces.
import * as GeneratedTaskService from '../../bindings/thoughtcompass/taskservice.js'
import { trackService } from './service-lifecycle.js'
// Methods taking envID as their first argument — injected from the active
// working environment (globalThis.__tcEnv, set by App on init/switch).
const SCOPED_CALLS = new Set(['Lists','CreateList','RenameList','DeleteList','ReorderLists','TasksIn','AllTasks','Completed','Detail','Search','TodayTasks','OverdueTasks','Home','QuickCapture','Breakdown','CreateTask','Board','WIPCount','CalendarEntries','Gantt','Activity','CreateEvent','UpdateEvent','DeleteEvent','EventsIn','Dependencies','Assistant','Archived','ArchiveTask','UnarchiveTask','SetArchivePinned','CompletedSince'])
const envArg = () => globalThis.__tcEnv || 'everything'
export const TaskService = trackService(Object.fromEntries(Object.entries(GeneratedTaskService).map(([k, v]) =>
  [k, typeof v === 'function' && SCOPED_CALLS.has(k) ? (...a) => v(envArg(), ...a) : v])))
export * as BackupService from '../../bindings/thoughtcompass/backupservice.js'
export * as NotificationService from '../../bindings/github.com/wailsapp/wails/v3/pkg/services/notifications/notificationservice.js'
