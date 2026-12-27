// Only send an invalidation hint. Every tab reads with its own session.
// Reusing one channel per document avoids echoing a write to its own page.
const channelName = "tally:workspace-invalidated:v1"
let channel: BroadcastChannel | undefined
const listeners = new Set<() => void>()

export function notifyWorkspaceChange(): void {
  try {
    const sender = channel ?? new window.BroadcastChannel(channelName)
    sender.postMessage(null)
    if (!channel) sender.close()
  } catch {
    // A committed write must still resolve in webviews without this API.
  }
}

export function listenForWorkspaceChange(refresh: () => void): () => void {
  try {
    if (!channel) {
      channel = new window.BroadcastChannel(channelName)
      channel.onmessage = () => listeners.forEach((listener) => listener())
    }
  } catch {
    return () => {}
  }
  listeners.add(refresh)
  return () => {
    listeners.delete(refresh)
    if (listeners.size === 0) {
      channel?.close()
      channel = undefined
    }
  }
}
