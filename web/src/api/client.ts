import createClient from 'openapi-fetch'
import type { components as compatibleComponents, paths as compatiblePaths } from './compatible'
import type { components, paths } from './schema'

/** Calls DataWell's API. Paths, parameters and results are typed by the contract. */
export const api = createClient<paths>({ baseUrl: globalThis.location?.origin })

/** The shapes in the API contract, for example Schemas['Person']. */
export type Schemas = components['schemas']

/** Calls the compatible API, the one that programs written for Databricks use. */
export const compatible = createClient<compatiblePaths>({ baseUrl: globalThis.location?.origin })

/** The shapes in that contract, for example CompatibleSchemas['IamGroup']. */
export type CompatibleSchemas = compatibleComponents['schemas']
