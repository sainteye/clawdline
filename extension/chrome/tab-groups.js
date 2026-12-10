const rootKey = tab => `control-root-${tab}`
const groupKey = group => `control-group-${group}`
const memberKey = tab => `control-member-${tab}`

const get = async key => (await chrome.storage.session.get(key))[key]
const isWeb = url => /^https?:\/\//i.test(url || "")
const getTab = id => chrome.tabs.get(id).catch(() => null)

const creating = new Map()
export async function ensureControlGroup(tab) {
  if (creating.has(tab)) return creating.get(tab)
  const create = (async () => {
    if (await get(rootKey(tab)) !== undefined) return
    const target = await getTab(tab)
    if (!target || target.pinned || target.groupId !== chrome.tabGroups.TAB_GROUP_ID_NONE) return
    const group = await chrome.tabs.group({ tabIds: tab, createProperties: { windowId: target.windowId } })
    try {
      await chrome.tabGroups.update(group, { title: `Clawdline · ${tab}`, color: "blue" })
      await chrome.storage.session.set({ [rootKey(tab)]: group, [groupKey(group)]: tab })
    } catch (error) {
      await chrome.tabs.ungroup(tab)
      throw error
    }
  })()
  creating.set(tab, create)
  try {
    await create
  } finally {
    creating.delete(tab)
  }
}

async function anchorFor(tab) {
  if (!tab || tab.groupId === chrome.tabGroups.TAB_GROUP_ID_NONE) return
  const ownGroup = await get(rootKey(tab.id))
  if (ownGroup !== undefined && ownGroup !== tab.groupId) return
  const anchor = await get(groupKey(tab.groupId))
  if (anchor && (anchor === tab.id || (await getTab(anchor))?.groupId === tab.groupId)) return anchor
}

export async function leaveControlGroup(tab) {
  if (await anchorFor(await getTab(tab))) await chrome.tabs.ungroup(tab)
}

export async function isSharedWith(tab, anchor) {
  const target = await getTab(tab)
  return isWeb(target?.pendingUrl || target?.url) && await anchorFor(target) === anchor
}

// Browser events can interleave between storage reads and writes. Process
// membership changes in order, using Chrome's present state for each event.
export function watchControlGroups(report, detach) {
  let pending = Promise.resolve()
  const enqueue = work => { pending = pending.then(work).catch(() => {}) }
  const send = (tab, anchor, joined, source) => report({ tab_group: { tab, anchor, joined, source } })

  async function sync(tabId, replay = false, source) {
    const tab = await getTab(tabId)
    const group = await get(rootKey(tabId))
    if (group !== undefined && tab?.groupId !== group) {
      const members = await chrome.tabs.query({ groupId: group })
      for (const member of members) await sync(member.id)
      await chrome.storage.session.remove(groupKey(group))
      if (!tab) await chrome.storage.session.remove(rootKey(tabId))
    }
    const previous = await get(memberKey(tabId))
    const anchor = source || isWeb(tab?.pendingUrl || tab?.url) ? await anchorFor(tab) : undefined
    if (previous && previous !== anchor) {
      await chrome.storage.session.remove(memberKey(tabId))
      await detach(tabId)
      send(tabId, previous, false)
    }
    if (anchor && anchor !== tabId && (source || replay || previous !== anchor)) {
      await chrome.storage.session.set({ [memberKey(tabId)]: anchor })
      send(tabId, anchor, true, source)
    }
  }

  chrome.tabs.onUpdated.addListener((tab, change, current) => {
    if (change.groupId !== undefined || change.url && current.groupId !== chrome.tabGroups.TAB_GROUP_ID_NONE) {
      enqueue(() => sync(tab))
    }
  })
  chrome.tabs.onRemoved.addListener(tab => enqueue(() => sync(tab)))
  chrome.tabs.onAttached.addListener(tab => enqueue(() => sync(tab)))

  chrome.webNavigation.onCreatedNavigationTarget.addListener(({ sourceTabId, tabId, url }) => {
    if (!isWeb(url)) return
    enqueue(async () => {
      const source = await getTab(sourceTabId)
      const anchor = await anchorFor(source)
      const target = await getTab(tabId)
      if (!anchor || !target) return
      if (target.groupId !== source.groupId) {
        if (target.groupId !== chrome.tabGroups.TAB_GROUP_ID_NONE) return
        await chrome.tabs.group({ tabIds: tabId, groupId: source.groupId })
      }
      await sync(tabId, false, sourceTabId)
    })
  })

  return () => enqueue(async () => {
    const stored = await chrome.storage.session.get(null)
    const tabs = new Set()
    for (const key of Object.keys(stored)) {
      if (key.startsWith(rootKey("")) || key.startsWith(memberKey(""))) tabs.add(Number(key.split("-").at(-1)))
      if (key.startsWith(groupKey(""))) {
        const members = await chrome.tabs.query({ groupId: Number(key.slice(groupKey("").length)) })
        for (const member of members) tabs.add(member.id)
      }
    }
    for (const tab of tabs) await sync(tab, true)
  })
}
