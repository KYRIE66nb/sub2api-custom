import type { OpenAIEndpointCapability } from '@/types'

const defaults: OpenAIEndpointCapability[] = ['chat_completions', 'embeddings']
const supported: OpenAIEndpointCapability[] = [...defaults, 'speech', 'seedance']

export function normalizeOpenAIEndpointCapabilities(values: readonly unknown[]) {
  const selected = supported.filter(value => values.includes(value))
  return selected.length ? selected : [...defaults]
}

// Only the original text + embeddings pair is implicit, not every pair of capabilities.
export function isDefaultOpenAIEndpointSet(values: OpenAIEndpointCapability[]) {
  return values.length === defaults.length && defaults.every(value => values.includes(value))
}
