import { z } from "zod";

// GET /api/factory: the read-only factory floor. Enum-like strings stay
// z.string() so a newer server's values pass through, and a malformed row is
// dropped rather than blanking the whole floor.

function lenientArray<T extends z.ZodType>(schema: T) {
  return z
    .array(z.unknown())
    .optional()
    .default([])
    .catch([])
    .transform((rows) =>
      rows.flatMap((row) => {
        const parsed = schema.safeParse(row);
        return parsed.success ? [parsed.data as z.output<T>] : [];
      }),
    );
}

const FactoryIssueSchema = z.object({
  id: z.string(),
  identifier: z.string().catch(""),
  number: z.number().catch(0),
  title: z.string().catch(""),
  status: z.string().catch(""),
}).loose();

const FactoryAgentSchema = z.object({
  id: z.string(),
  name: z.string().catch(""),
  avatar_url: z.string().nullable().optional().default(null).catch(null),
  status: z.string().catch(""),
}).loose();

const FactoryTaskSchema = z.object({
  id: z.string(),
  agent_id: z.string(),
  state: z.string().catch("waiting"),
  since: z.string().catch(""),
  issue: FactoryIssueSchema,
}).loose();

const FactoryActorSchema = z.object({ type: z.string(), id: z.string() }).loose();

const FactoryBlockedSchema = z.object({
  issue: FactoryIssueSchema,
  since: z.string().catch(""),
  assignee: FactoryActorSchema.nullable().optional().default(null).catch(null),
  asked_by: FactoryActorSchema.nullable().optional().default(null).catch(null),
  question: z.string().catch(""),
}).loose();

export const FactorySchema = z.object({
  agents: lenientArray(FactoryAgentSchema),
  tasks: lenientArray(FactoryTaskSchema),
  blocked: lenientArray(FactoryBlockedSchema),
  shipped_7d: z.number().optional().default(0).catch(0),
  generated_at: z.string().optional().default("").catch(""),
}).loose();

export type FactoryIssue = z.output<typeof FactoryIssueSchema>;
export type FactoryAgent = z.output<typeof FactoryAgentSchema>;
export type FactoryTask = z.output<typeof FactoryTaskSchema>;
export type FactoryActor = z.output<typeof FactoryActorSchema>;
export type FactoryBlocked = z.output<typeof FactoryBlockedSchema>;
export type Factory = z.output<typeof FactorySchema>;

export const EMPTY_FACTORY: Factory = { agents: [], tasks: [], blocked: [], shipped_7d: 0, generated_at: "" };
