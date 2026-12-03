import { clusterSnapshotReader } from '../snapshot'
import { nodePageSchema } from './schema'

export const readNodes = clusterSnapshotReader('nodes', nodePageSchema)
