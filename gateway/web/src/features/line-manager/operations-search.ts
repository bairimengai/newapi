import { z } from 'zod'

export const operationsSearch = z.object({
  line: z.string().optional(),
  alias: z.string().optional(),
  q: z.string().optional(),
  abnormal: z.boolean().optional(),
  page: z.number().int().positive().optional(),
})

export type OperationsSearch = z.infer<typeof operationsSearch>
