import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { request } from '@/features/session/client'
import { fleetSample } from './fleet-schema'
import { hostDetails } from './host/schema'
import { projectObservation } from './projects/schema'
import { protectionObservation } from './protection/schema'
import { mysqlArchiveObservation } from './protection/mysql-archive-schema'
import { postgresWALObservation } from './protection/postgres-wal-schema'
import { mysqlInventory } from './databases/mysql-schema'
import { postgresInventory } from './databases/postgres-schema'

const connector = z.object({
  id: z.string(),
  agent: z.string(),
  status: z.enum(['pending', 'online', 'offline', 'revoked']),
  sequence: z.number().int().nonnegative(),
  last_seen_at: time.optional(),
  observed_at: time.optional(),
})
const resource = z.object({
  id: z.string(),
  parent: z.string().optional(),
  fleet: fleetSample.optional(),
  project: projectObservation.optional(),
  host: hostDetails.optional(),
  protection: protectionObservation.optional(),
  mysql_inventory: mysqlInventory.optional(),
  mysql_binlog: mysqlArchiveObservation.optional(),
  postgres_wal: postgresWALObservation.optional(),
  postgres_inventory: postgresInventory.optional(),
  kind: z.enum(['k3s-fleet', 'k3s-fleet-node', 'colima-profile', 'lima-vm', 'linux-host', 'docker-engine', 'docker-image', 'docker-network', 'docker-volume', 'compose-project', 'compose-service', 'container', 'network', 'volume', 'podman-engine', 'podman-image', 'podman-network', 'podman-volume', 'container-registry', 'kubernetes-cluster', 'kubernetes-namespace', 'kubernetes-node', 'kubernetes-workload', 'native-project', 'protection-schedule', 'mysql-binlog-archive', 'postgres-wal-archive', 'postgres-instance', 'mysql-instance']),
  name: z.string(),
  state: z.enum(['running', 'stopped', 'degraded', 'unknown']),
  runtime: z.string().optional(),
  kiri: z.object({
    environments: z.array(z.object({
      name: z.string(), kind: z.enum(['machine', 'k3s']),
      state: z.enum(['running', 'stopped', 'degraded', 'unknown']),
    })).max(128).optional(),
    limits_probed: z.boolean(),
    version: z.string(), awake: z.boolean(), stopped: z.boolean(), read_only: z.boolean(),
    agent_bytes: z.number().int().nonnegative(), used_bytes: z.number().int().nonnegative(),
    oom_kills: z.number().int().nonnegative(),
  }).optional(),
  compose_engine_sha256: z.string().regex(/^[a-f0-9]{64}$/u).optional(),
  utilization: z.object({
    source: z.enum(['docker-engine', 'kubernetes-metrics', 'vm-guest', 'linux-proc']),
    measured_at: time,
    window_ms: z.number().int().positive(),
    cpu_milli: z.number().int().nonnegative(),
    memory_bytes: z.number().int().nonnegative(),
  }).optional(),
  cpu_milli: z.number().int().nonnegative().optional(),
  cpu: z.number().int().nonnegative().optional(),
  memory_bytes: z.number().int().nonnegative().optional(),
  disk_bytes: z.number().int().nonnegative().optional(),
})
const page = z.object({ items: z.array(connector).max(50), next: z.string().optional() })
const snapshot = connector.extend({ resources: z.array(resource).max(500) })

export type Connector = z.infer<typeof connector>
export type LocalResource = z.infer<typeof resource>

export function readConnectors(target: string, signal: AbortSignal) {
  return request(target, { signal }, page)
}

export function readSnapshot(target: string, signal: AbortSignal) {
  return request(target, { signal }, snapshot)
}
