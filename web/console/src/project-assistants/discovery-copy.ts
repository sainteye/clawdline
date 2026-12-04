import {catalogWord} from "../catalog"

export function discoveryWord(key:string, variables?:Record<string,string|number>) {
  const word=catalogWord("projectAssistants","discovery."+key)
  return variables?word.replace(/\{(\w+)\}/g,(whole,name:string)=>String(variables[name]??whole)):word
}
