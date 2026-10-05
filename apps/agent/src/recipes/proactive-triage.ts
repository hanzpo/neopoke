export const TRIAGE_KINDS = ["personal", "school", "recruiting", "finance_admin", "automated", "marketing"] as const;

export interface InboxMessage {
  id: string;
  threadId: string;
  from: string;
  subject: string;
  snippet: string;
  date: string;
}

export interface TriageScore {
  needs: number;
  urgency: number;
  kind: (typeof TRIAGE_KINDS)[number];
  injection: number;
}

export class TriageValidationError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "TriageValidationError";
  }
}

function record(value: unknown, field: string): Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) throw new TriageValidationError(`${field} must be an object`);
  return value as Record<string, unknown>;
}

function finite(value: unknown, field: string, min: number, max: number): number {
  if (typeof value !== "number" || !Number.isFinite(value) || value < min || value > max)
    throw new TriageValidationError(`${field} must be a finite number from ${min} to ${max}`);
  return value;
}

function probabilityRecord(value: unknown, field: string): Record<string, number> {
  const source = record(value, field);
  const entries = Object.entries(source);
  if (!entries.length) throw new TriageValidationError(`${field} must not be empty`);
  const result: Record<string, number> = {};
  for (const [key, probability] of entries) {
    if (!key) throw new TriageValidationError(`${field} contains an empty key`);
    if (typeof probability !== "number" || !Number.isFinite(probability) || probability < 0 || probability > 1)
      throw new TriageValidationError(`${field} contains an invalid probability`);
    result[key] = probability;
  }
  return result;
}

function requireType(answer: Record<string, unknown>, expected: string, field: string) {
  if (answer.type !== expected) throw new TriageValidationError(`${field}.type must be ${expected}`);
}

/** Validate the untrusted Jev response completely before any value is formatted or persisted. */
export function validateTriageAnswers(value: unknown): TriageScore {
  const answers = record(value, "answers");

  const needs = record(answers.needs_action, "answers.needs_action");
  requireType(needs, "noul", "answers.needs_action");
  const needsValue = finite(needs.noul, "answers.needs_action.noul", 0, 1);

  const urgency = record(answers.urgency, "answers.urgency");
  requireType(urgency, "score", "answers.urgency");
  finite(urgency.score, "answers.urgency.score", 0, 3);
  finite(urgency.confidence, "answers.urgency.confidence", 0, 1);
  const legend = record(urgency.legend, "answers.urgency.legend");
  const probabilities = probabilityRecord(urgency.probabilities, "answers.urgency.probabilities");
  const levels = ["0", "1", "2", "3"];
  if (Object.keys(probabilities).length !== levels.length || levels.some((level) => !(level in probabilities)))
    throw new TriageValidationError("answers.urgency.probabilities must contain levels 0 through 3");
  if (Object.keys(legend).length !== levels.length)
    throw new TriageValidationError("answers.urgency.legend must contain levels 0 through 3");
  for (const level of levels) {
    if (typeof legend[level] !== "string" || !legend[level])
      throw new TriageValidationError(`answers.urgency.legend.${level} must be a non-empty string`);
  }
  const urgencyValue = Number(levels.reduce((a, b) => (probabilities[a]! >= probabilities[b]! ? a : b)));

  const kind = record(answers.kind, "answers.kind");
  requireType(kind, "choice", "answers.kind");
  finite(kind.confidence, "answers.kind.confidence", 0, 1);
  const kindProbabilities = probabilityRecord(kind.probabilities, "answers.kind.probabilities");
  for (const option of TRIAGE_KINDS) {
    if (!(option in kindProbabilities)) throw new TriageValidationError(`answers.kind.probabilities.${option} is required`);
  }
  if (Object.keys(kindProbabilities).length !== TRIAGE_KINDS.length)
    throw new TriageValidationError("answers.kind.probabilities contains an unknown option");
  if (typeof kind.choice !== "string" || !TRIAGE_KINDS.includes(kind.choice as (typeof TRIAGE_KINDS)[number]))
    throw new TriageValidationError("answers.kind.choice is invalid");

  const injection = record(answers.injection, "answers.injection");
  requireType(injection, "noul", "answers.injection");
  const injectionValue = finite(injection.noul, "answers.injection.noul", 0, 1);

  return { needs: needsValue, urgency: urgencyValue, kind: kind.choice as TriageScore["kind"], injection: injectionValue };
}

function stringField(source: Record<string, unknown>, field: keyof InboxMessage): string {
  const value = source[field];
  if (typeof value !== "string") throw new TriageValidationError(`message.${field} must be a string`);
  return value;
}

export function validateInboxMessage(value: unknown): InboxMessage {
  const source = record(value, "message");
  const message: InboxMessage = {
    id: stringField(source, "id"),
    threadId: stringField(source, "threadId"),
    from: stringField(source, "from"),
    subject: stringField(source, "subject"),
    snippet: stringField(source, "snippet"),
    date: stringField(source, "date"),
  };
  if (!message.id) throw new TriageValidationError("message.id must not be empty");
  return message;
}

/** A content-free, bounded diagnostic suitable for scheduler history. */
export function triageDiagnostic(error: unknown): string {
  if (error instanceof TriageValidationError) return error.message.slice(0, 180);
  if (typeof error === "object" && error !== null) {
    const source = error as { name?: unknown; status?: unknown };
    const name = typeof source.name === "string" && /^[A-Za-z][A-Za-z0-9]*Error$/.test(source.name) ? source.name : "Error";
    const status = typeof source.status === "number" && Number.isInteger(source.status) ? ` status=${source.status}` : "";
    return `${name}${status}`.slice(0, 180);
  }
  return "Error";
}

export interface TriageMessageDeps {
  isSeen(id: string): boolean;
  score(message: InboxMessage): Promise<TriageScore>;
  persist(message: InboxMessage, score: TriageScore): void;
  urgentInterrupt: boolean;
  logSuccess(message: InboxMessage, score: TriageScore): void;
  logFailure(messageRef: string, diagnostic: string): void;
}

const ACCOUNT_CHANGE = [
  /\b(?:password|email(?: address)?|recovery (?:email|phone|method)|security (?:info|settings?|questions?)|two[- ](?:factor|step) (?:authentication|verification)|2fa|mfa)\b.{0,40}\b(?:(?:was|were|has been|have been) )?(?:changed|updated|removed|disabled|turned off)\b/,
  /\b(?:changed|updated|removed|disabled|turned off)\b.{0,40}\b(?:your )?(?:password|email(?: address)?|recovery (?:email|phone|method)|security (?:info|settings?|questions?)|two[- ](?:factor|step) (?:authentication|verification)|2fa|mfa)\b/,
  /\b(?:password|credentials?) (?:was|were|has been|have been) reset\b/,
];

const EXPLICIT_COMPROMISE = [
  /\b(?:unauthori[sz]ed|fraudulent) (?:access|activity|login|log-in|sign-in|transaction)\b/,
  /\b(?:account|password|credentials?) (?:is |was |may be |has been )?(?:compromised|hacked|stolen)\b/,
  /\b(?:suspicious|malicious) activity (?:was |has been )?(?:detected|found|confirmed)\b/,
  /\b(?:login|log-in|sign-in|access) (?:was |has been )?(?:blocked|denied) (?:because|due to|for)\b.{0,30}\b(?:suspicious|malicious|unauthori[sz]ed)\b/,
];

const ROUTINE_NEW_LOGIN = [
  /\baccess from (?:a )?(?:new|unrecognized|unrecognised|unknown) (?:computer|device|browser|location|address|ip address)\b/,
  /\b(?:new|unrecognized|unrecognised|unknown) (?:computer|device|browser|location|address|ip address)\b.{0,50}\b(?:login|log-in|logged in|sign-in|signed in|access|authentication|verification)\b/,
  /\b(?:login|log-in|logged in|sign-in|signed in|access|authentication|verification)\b.{0,50}\b(?:from|on|using) (?:a )?(?:new|unrecognized|unrecognised|unknown) (?:computer|device|browser|location|address|ip address)\b/,
  /\b(?:authenticate|verify|confirm|approve)\b.{0,40}\b(?:login|log-in|sign-in)\b.{0,40}\b(?:new|unrecognized|unrecognised|unknown) (?:computer|device|browser|location|address|ip address)\b/,
  /\bdevice (?:we|you) (?:have not|haven't|do not|don't) (?:seen|used|recognized|recognised)\b/,
];

/** Suppress only routine new-login notices, never explicit compromise or account-change reports. */
export function isRoutineNewLoginNotice(message: InboxMessage): boolean {
  const text = `${message.subject}\n${message.snippet}`.toLowerCase().replace(/\s+/g, " ");
  if (ACCOUNT_CHANGE.some((pattern) => pattern.test(text)) || EXPLICIT_COMPROMISE.some((pattern) => pattern.test(text))) return false;
  return ROUTINE_NEW_LOGIN.some((pattern) => pattern.test(text));
}

/** Process each message independently so a bad response remains retryable and cannot abort the batch. */
export async function processTriageMessages(values: unknown[], deps: TriageMessageDeps): Promise<string[]> {
  const urgent: string[] = [];
  for (let index = 0; index < values.length; index++) {
    const raw = values[index];
    let reference = `index=${index}`;
    try {
      if (typeof raw === "object" && raw !== null && typeof (raw as { id?: unknown }).id === "string")
        reference = `id=${(raw as { id: string }).id.slice(0, 80)}`;
      const message = validateInboxMessage(raw);
      if (deps.isSeen(message.id)) continue;
      const score = await deps.score(message);
      deps.persist(message, score);
      deps.logSuccess(message, score);
      if (deps.urgentInterrupt && score.urgency >= 3 && score.needs >= 0.5 && score.injection < 0.5 && !isRoutineNewLoginNotice(message))
        urgent.push(message.id);
    } catch (error) {
      deps.logFailure(reference, triageDiagnostic(error));
    }
  }
  return urgent;
}
