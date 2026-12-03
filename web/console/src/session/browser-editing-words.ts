import { catalogWord } from "../catalog.js"

const en = {
  fieldTools: "Page field editing",
  selectAll: "Select all field text",
  clear: "Clear field",
  undo: "Undo",
  redo: "Redo",
}

const zhHant = {
  fieldTools: "編輯網頁欄位",
  selectAll: "全選欄位文字",
  clear: "清空欄位",
  undo: "復原",
  redo: "重做",
}

export function browserEditingWord(key: keyof typeof en & keyof typeof zhHant): string {
  return catalogWord("browserEditing", key)
}
