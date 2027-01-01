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

export function useRunning() {
  const person = useSessionStore()
  const mayRun = ref(false)
  const results = ref<Record<string, Result>>({})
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
  onBeforeUnmount(() => { left = true })

  const active = computed(() => Object.values(results.value).filter(({ run }) => going(run)))
  const busy = computed(() => starting.value.length > 0 || active.value.length > 0)
  const session = computed(() => sessions.value.find((one) => one.cluster_id === cluster.value))
  const path = () => ({ id: String(notebook) })

  /** Asks what there is now, and then for new output. */
  async function look() {
    const mine = ++asks
    const { data } = await api.GET('/datawell/1/notebooks/{id}/runs', { params: { path: path() } })
    if (!data) throw new Error('no answer')
    if (left || mine !== asks) return
    mayRun.value = data.may_run
    sessions.value = data.sessions
    for (const run of data.runs) {
      const now = results.value[run.cell]
      if (now && now.run.run_id > run.run_id) continue // an answer from before
      if (now?.run.run_id === run.run_id) now.run = run
      else results.value[run.cell] = { run, outputs: [], next: 0 }
    }
    for (const run of data.runs) {
      const now = results.value[run.cell]
      if (!now || run.cleared || now.run.run_id !== run.run_id) continue
      while (now.outputs.length < run.outputs) {
        const { data: more } = await api.GET('/datawell/1/notebooks/{id}/runs/{run}/outputs', { params: { path: { ...path(), run: String(run.run_id) }, query: { from: now.next } } })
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
  async function follow() {
    if (following) return
    following = true
    try {
      for (;;) {
        try {
          await look()
          silent.value = false
        } catch {
          silent.value = true
        }
        if (left || (!silent.value && !active.value.length)) return
        await pause(silent.value ? 3000 : 1000)
        if (left) return
      }
    } finally {
      following = false
    }
  }

  /** Only someone's own clusters run their code. */
  async function listClusters() {
    const { data } = await compatible.GET('/api/2.1/clusters/list')
    if (!data) throw new Error('no answer')
    clusters.value = (data.clusters ?? []).filter((one) => one.single_user_name === person.user?.emailAddress)
    if (!clusters.value.some((one) => one.cluster_id === cluster.value)) {
      const last = sessions.value.find((one) => !one.ended_at && clusters.value.some((c) => c.cluster_id === one.cluster_id))?.cluster_id
      cluster.value = last ?? (clusters.value.find((one) => one.state === 'RUNNING') ?? clusters.value[0])?.cluster_id ?? ''
    }
  }

  async function open(id: number) {
    notebook = id
    await follow()
    if (mayRun.value && !left) await listClusters().catch(() => {}) // running says what is wrong
  }

  /** Makes sure that there is a cluster and that it runs. Without one, it makes one. */
  async function ready(wanted: () => boolean): Promise<Trouble | undefined> {
    await listClusters()
    if (!cluster.value) {
      const { data: versions } = await compatible.GET('/api/2.1/clusters/spark-versions')
      const version = versions?.versions?.[0]?.key
      if (!version) return 'failed'
      if (!wanted()) return
      const { data, response } = await compatible.POST('/api/2.1/clusters/create', { body: { cluster_name: 'Notebooks', spark_version: version } })
      if (!data?.cluster_id) return response.status === 403 ? 'noCluster' : 'failed'
      cluster.value = data.cluster_id
    }
    const id = cluster.value
    let asked = false
    for (;;) {
      await listClusters()
      const now = clusters.value.find((one) => one.cluster_id === id)
      if (!wanted() || !now) return now ? undefined : 'failed'
      if (now.state === 'RUNNING') return
      if (now.state === 'TERMINATED') {
        if (asked) return 'noStart'
        asked = true
        const { response } = await compatible.POST('/api/2.1/clusters/start', { body: { cluster_id: id } })
        if (!response.ok) return response.status === 403 ? 'noCluster' : 'failed'
      } else asked = true
      await pause(1500)
      if (!wanted()) return
    }
  }

  let turn = 0
  async function run(cells: Asked[]) {
    if (!cells.length || starting.value.length) return
    const mine = ++turn
    const wanted = () => !left && mine === turn
    trouble.value = undefined
    starting.value = cells.map((one) => one.cell)
    let wrong: Trouble | undefined
    try {
      wrong = await ready(wanted)
      if (!wanted()) return
      if (!wrong) {
        const { data, response } = await api.POST('/datawell/1/notebooks/{id}/runs', { params: { path: path() }, body: { cluster_id: cluster.value, cells } })
        if (data) {
          asks++ // an answer on its way is from before
          data.runs.forEach((run_id, i) => {
            const { cell, language, text } = cells[i]!
            results.value[cell] = { run: { run_id, session_id: '', cell, language, text, state: 'QUEUED', cleared: false, outputs: 0 }, outputs: [], next: 0 }
          })
        } else wrong = response.status === 429 ? 'full' : response.status === 403 || response.status === 404 ? 'refused' : 'failed'
      }
    } catch {
      wrong = 'failed'
    }
    if (!wanted()) return
    trouble.value = wrong
    starting.value = []
    void follow()
  }

  async function stop() {
    turn++ // nothing that still waits for the cluster
    starting.value = []
    if (!active.value.length) return
    stopAsked.value ||= Date.now()
    await send('/datawell/1/notebooks/{id}/interrupt')
  }
  async function restart() {
    turn++
    starting.value = []
    await send('/datawell/1/notebooks/{id}/restart')
  }
  async function send(what: '/datawell/1/notebooks/{id}/interrupt' | '/datawell/1/notebooks/{id}/restart') {
    trouble.value = undefined
    try {
      const { response } = await api.POST(what, { params: { path: path() }, body: { cluster_id: cluster.value } })
      if (!response.ok) trouble.value = response.status === 403 ? 'refused' : 'failed'
    } catch {
      trouble.value = 'failed'
    }
    void follow()
  }
  return { mayRun, results, session, clusters, cluster, starting, busy, trouble, silent, stopAsked, open, run, stop, restart }
}
