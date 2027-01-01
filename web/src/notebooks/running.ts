import { computed, onBeforeUnmount, ref } from 'vue'
import { api, compatible, type CompatibleSchemas, type Schemas } from '../api/client'
import { useSessionStore } from '../stores/session'

// Running the cells of one notebook. The server keeps what is to run and what came out,
// so that leaving the page stops nothing, and this only asks for it.
export type Output = Schemas['NotebookOutput']
type Run = Schemas['NotebookRun']
type Cluster = CompatibleSchemas['ComputeClusterDetails']
/** What the page shows below a cell. */
export interface Result { run: Run; outputs: Output[]; next: number }
export interface Asked { cell: string; language: Schemas['NotebookCells']['cells'][number]['language']; text: string }
/** Why nothing runs, as the end of a message key. */
export type Trouble = 'noCluster' | 'refused' | 'noStart' | 'full' | 'failed'

const going = (run: Run) => run.state === 'QUEUED' || run.state === 'RUNNING'
const pause = (ms: number) => new Promise((done) => setTimeout(done, ms))
/** An answer that takes longer doesn't come any more. */
const soon = () => ({ signal: AbortSignal.timeout(20_000) })
/** No cluster waits for longer: the server gives up after 30 minutes. */
const longestStart = 35 * 60_000
/** Asking again doesn't help. */
class Refused extends Error {}
function check(response: Response) {
  if ([401, 403, 404].includes(response.status)) throw new Refused()
  if (!response.ok) throw new Error('no answer')
}

export function useRunning() {
  const person = useSessionStore()
  const mayRun = ref(false)
  /** Who saved the notebook last. Running it runs their code. */
  const latest = ref<{ version: number; by?: string; at?: string }>()
  const results = ref(new Map<string, Result>())
  const sessions = ref<Schemas['NotebookSession'][]>([])
  const clusters = ref<Cluster[]>([])
  const cluster = ref('')
  /** Cells that wait until the cluster runs. */
  const starting = ref<string[]>([])
  const trouble = ref<Trouble>()
  /** Whether the last answer from the server is missing. What runs goes on. */
  const silent = ref(false)
  /** When someone asked to stop, to offer a restart if nothing happens. */
  const stopAsked = ref(0)
  let notebook = 0
  let left = false
  let asks = 0

  const active = computed(() => [...results.value.values()].filter(({ run }) => going(run)))
  /** The cluster that cells are on their way to. */
  const sending = ref('')
  const busy = computed(() => starting.value.length > 0 || !!sending.value || active.value.length > 0)
  const session = computed(() => sessions.value.find((one) => one.cluster_id === cluster.value))
  const path = () => ({ id: String(notebook) })

  /** Asks what there is now, and then for new output. */
  async function look() {
    const mine = ++asks
    const { data, response } = await api.GET('/datawell/1/notebooks/{id}/runs', { params: { path: path() }, ...soon() })
    check(response)
    if (!data) throw new Error('no answer')
    if (left || mine !== asks) return
    mayRun.value = data.may_run
    latest.value = data.version ? { version: data.version, by: data.saved_by, at: data.saved_at } : undefined
    sessions.value = data.sessions
    for (const run of data.runs) {
      const now = results.value.get(run.cell)
      if (now && now.run.run_id > run.run_id) continue // an answer from before
      if (now?.run.run_id === run.run_id) now.run = run
      else results.value.set(run.cell, { run, outputs: [], next: 0 })
    }
    // The buttons are about the cluster in which something runs.
    const where = active.value.map(({ run }) => data.sessions.find((one) => one.session_id === run.session_id)?.cluster_id).filter((id) => id !== undefined)
    if (where.length && !where.includes(cluster.value) && !starting.value.length && !sending.value) cluster.value = where[0]!
    for (const run of data.runs) {
      const now = results.value.get(run.cell)
      if (!now || run.cleared || now.run.run_id !== run.run_id) continue
      while (now.outputs.length < run.outputs) {
        const { data: more, response } = await api.GET('/datawell/1/notebooks/{id}/runs/{run}/outputs', { params: { path: { ...path(), run: String(run.run_id) }, query: { from: now.next } }, ...soon() })
        if (response.status === 404) break // it was cleared just now
        check(response)
        if (!more) throw new Error('no answer')
        if (left || mine !== asks) return
        if (!more.outputs.length) break
        now.outputs.push(...more.outputs)
        now.next = more.next
      }
    }
    if (!active.value.length) stopAsked.value = 0
  }

  let following = false
  let again = false
  /** Asks until nothing runs any more. */
  async function follow() {
    again = true
    if (following || !notebook) return
    following = true
    try {
      while (again || silent.value || active.value.length) {
        again = false
        try {
          await look()
          silent.value = false
        } catch (error) {
          if (error instanceof Refused) {
            silent.value = mayRun.value = false
            trouble.value = 'refused'
            return
          }
          silent.value = true
        }
        if (left) return
        if (!again && (silent.value || active.value.length)) await pause(silent.value ? 3000 : 1000)
        if (left) return
      }
    } finally {
      following = false
    }
  }
  // Another tab can have started something meanwhile.
  const back = () => { if (document.visibilityState === 'visible') void follow() }
  window.addEventListener('focus', back)
  document.addEventListener('visibilitychange', back)
  onBeforeUnmount(() => {
    left = true
    window.removeEventListener('focus', back)
    document.removeEventListener('visibilitychange', back)
  })

  /** Only someone's own clusters run their code. */
  async function listClusters() {
    const { data } = await compatible.GET('/api/2.1/clusters/list', soon())
    if (!data) throw new Error('no answer')
    if (left) return
    clusters.value = (data.clusters ?? []).filter((one) => one.single_user_name === person.user?.emailAddress)
    if (!clusters.value.some((one) => one.cluster_id === cluster.value)) {
      const last = sessions.value.find((one) => !one.ended_at && clusters.value.some((c) => c.cluster_id === one.cluster_id))?.cluster_id
      cluster.value = last ?? (clusters.value.find((one) => one.state === 'RUNNING') ?? clusters.value[0])?.cluster_id ?? ''
    }
  }

  async function open(id: number) {
    notebook = id
    await look().catch(() => {}) // follow says what is wrong
    if (left) return
    void follow()
    if (mayRun.value) await listClusters().catch(() => {}) // running says what is wrong
  }

  /** Chooses a cluster, and makes one if there is none. */
  async function choose(wanted: () => boolean): Promise<Trouble | undefined> {
    await listClusters()
    if (cluster.value || !wanted()) return
    const { data: versions } = await compatible.GET('/api/2.1/clusters/spark-versions', soon())
    const version = versions?.versions?.[0]?.key
    if (!version) return 'failed'
    if (!wanted()) return
    const { data, response } = await compatible.POST('/api/2.1/clusters/create', { body: { cluster_name: 'Notebooks', spark_version: version }, ...soon() })
    if (!data?.cluster_id) return response.status === 403 ? 'noCluster' : 'failed'
    cluster.value = data.cluster_id
  }
  /** Makes sure that there is a cluster and that it runs, and says which one. */
  async function ready(wanted: () => boolean): Promise<{ id?: string; wrong?: Trouble }> {
    // One tab after the other, or two would make two. Browsers have this only with HTTPS.
    const locks = navigator.locks as LockManager | undefined
    const wrong = locks ? await locks.request('datawell.cluster', () => choose(wanted)) : await choose(wanted)
    if (wrong || !wanted()) return { wrong }
    const id = cluster.value
    const end = Date.now() + longestStart
    let asked = false
    while (Date.now() < end) {
      await listClusters()
      const now = clusters.value.find((one) => one.cluster_id === id)
      if (!wanted()) return {}
      if (!now) return { wrong: 'failed' }
      if (now.state === 'RUNNING') return { id }
      if (now.state === 'TERMINATED') {
        if (asked) return { wrong: 'noStart' }
        const { response } = await compatible.POST('/api/2.1/clusters/start', { body: { cluster_id: id }, ...soon() })
        if (!response.ok) return { wrong: response.status === 403 ? 'noCluster' : 'failed' }
      }
      asked = true
      await pause(1500)
      if (!wanted()) return {}
    }
    return { wrong: 'noStart' }
  }

  let turn = 0
  async function run(cells: Asked[]) {
    if (!cells.length || starting.value.length || sending.value) return
    const mine = ++turn
    const wanted = () => !left && mine === turn
    trouble.value = undefined
    starting.value = cells.map((one) => one.cell)
    let wrong: Trouble | undefined
    let sent = ''
    try {
      const found = await ready(wanted)
      if (!wanted()) return
      wrong = found.wrong
      if (found.id) {
        sent = sending.value = cluster.value = found.id
        const { data, response } = await api.POST('/datawell/1/notebooks/{id}/runs', { params: { path: path() }, body: { cluster_id: sent, cells }, ...soon() })
        if (data) {
          asks++ // an answer on its way is from before
          data.runs.forEach((run_id, i) => {
            const { cell, language, text } = cells[i]!
            results.value.set(cell, { run: { run_id, session_id: '', cell, language, text, state: 'QUEUED', cleared: false, outputs: 0 }, outputs: [], next: 0 })
          })
        } else wrong = response.status === 429 ? 'full' : response.status === 403 || response.status === 404 ? 'refused' : 'failed'
      }
    } catch {
      wrong = 'failed'
    }
    // Someone stopped it while it was on its way, and may have left since.
    if (sent && mine !== turn) await interrupt(sent)
    if (sent) sending.value = '' // or it could be that of a newer run
    if (left) return
    if (mine === turn) {
      trouble.value = wrong
      starting.value = []
    }
    void follow()
  }

  /** Stops what runs in the cluster, and only there. */
  const interrupt = (where: string) => send('/datawell/1/notebooks/{id}/interrupt', where)
  async function stop() {
    turn++ // nothing that still waits for the cluster
    starting.value = []
    if (!active.value.length) return
    stopAsked.value ||= Date.now()
    await interrupt(cluster.value)
  }
  async function restart() {
    turn++
    starting.value = []
    await send('/datawell/1/notebooks/{id}/restart', cluster.value)
  }
  async function send(what: '/datawell/1/notebooks/{id}/interrupt' | '/datawell/1/notebooks/{id}/restart', where: string) {
    trouble.value = undefined
    try {
      const { response } = await api.POST(what, { params: { path: path() }, body: { cluster_id: where }, ...soon() })
      if (!response.ok) trouble.value = response.status === 403 ? 'refused' : 'failed'
    } catch {
      trouble.value = 'failed'
    }
    if (!left) void follow()
  }
  return { mayRun, latest, results, session, clusters, cluster, starting, busy, trouble, silent, stopAsked, open, refresh: follow, run, stop, restart }
}
