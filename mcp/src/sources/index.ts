import type { CapabilitySourceConfig } from '../mcp-capability-views/types.js';
import { buildingOperationSource } from './building-operation.js';

export function configuredSources(env: NodeJS.ProcessEnv): CapabilitySourceConfig[] {
  return [buildingOperationSource(env)];
}
