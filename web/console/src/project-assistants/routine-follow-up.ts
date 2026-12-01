// A follow-up shows the person its plain title and keeps the Bot's own note
// behind a disclosure. Follow-ups saved before titles existed show the note.
export function followUpLines(d:{title?:string;name:string;instruction:string}):{line:string;note:string}{
  const title=d.title?.trim()??""
  if(title)return {line:title,note:d.instruction.trim()===title?"":d.instruction}
  return {line:d.instruction||d.name,note:""}
}
