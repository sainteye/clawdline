import type {ProjectAssistantWorkLink} from "@clawdline/contract"

export type WorkDestination = Pick<ProjectAssistantWorkLink,"board_item_id"|"task_id"|"target_project_id"|"worker_session"|"worker_terminal">&{
  fence:Pick<ProjectAssistantWorkLink["fence"],"key">&{project:Pick<ProjectAssistantWorkLink["fence"]["project"],"machine_id"|"project_id">}
}
export type OpenWorkDestination = (work:WorkDestination,view?:"session")=>void
