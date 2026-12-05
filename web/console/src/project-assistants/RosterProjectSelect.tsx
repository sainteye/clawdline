import type * as W from "@clawdline/contract"
import { PaSelect } from "./PaSelect"
import { ProjectMark } from "./ProjectMark"
import { personalBotsIcon, type RosterProjects } from "./roster-project-filter"
import type { Words } from "./words"


/**
 * The roster's Project filter, each Project with its mark and Bot count, most used first.
 * With a single Project, or while sorting or showing the tower, it is the plain Bot count.
 */
export function RosterProjectSelect({projects,tower,sorting,counted,several,named,icons,w}:{
  projects:RosterProjects;tower:boolean;sorting:boolean;counted:boolean;
  /** With several machines each Project names its machine. */
  several:boolean;named:(machineID:string)=>string;icons?:ReadonlyMap<string,W.Icon>;w:Words
}) {
  if(tower||sorting||projects.choices.length<2)return <span>{counted&&`${w.total} ${projects.shown.length}`}</span>
  return <div className="pa-roster-project">
    <PaSelect compact ariaLabel={w.rosterProjectFilter} value={projects.project} onChange={projects.choose}
      options={[
        {value:"",label:`${w.rosterAllProjects} · ${projects.total}`},
        ...projects.choices.map(choice=>({value:choice.key,label:`${projects.nameOf(choice)} · ${choice.bots}`,icon:<ProjectMark icon={choice.personal?personalBotsIcon:icons?.get(choice.key)} size={14}/>,hint:several?named(choice.machineID):undefined}))
      ]}/>
  </div>
}
