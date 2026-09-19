// Typed surface over TypeSafe's System One API (Jev).
// POST https://api.typesafe.ai/v1/systemone

export type JevState = string | object;

export interface BooleanQuestion {
  type: "noul";
  instructions: string;
  criteria?: { true: string; false: string };
}

export interface ChoiceQuestion<K extends string = string> {
  type: "choice";
  instructions: string;
  /** option key -> description (null allowed for self-explanatory keys) */
  criteria: Record<K, string | null>;
}

export interface ScoreQuestion {
  type: "score";
  instructions: string;
  /** ordered lowest -> highest, at least two */
  criteria: string[];
}

export type Question = BooleanQuestion | ChoiceQuestion | ScoreQuestion;
export type Questions = Record<string, Question>;

export interface BooleanAnswer {
  type: "noul";
  /** P(true), 0..1 */
  noul: number;
}

export interface ChoiceAnswer<K extends string = string> {
  type: "choice";
  choice: K;
  probabilities: Record<K, number>;
  confidence: number;
}

export interface ScoreAnswer {
  type: "score";
  /** interpolated across levels, 0..(levels-1) */
  score: number;
  legend: Record<string, string>;
  probabilities: Record<string, number>;
  confidence: number;
}

export type Answer = BooleanAnswer | ChoiceAnswer | ScoreAnswer;

export type AnswerFor<Q extends Question> = Q extends ChoiceQuestion<infer K>
  ? ChoiceAnswer<K>
  : Q extends ScoreQuestion
    ? ScoreAnswer
    : BooleanAnswer;

export type Answers<Qs extends Questions> = { [K in keyof Qs]: AnswerFor<Qs[K]> };

export interface JevResponse<Qs extends Questions> {
  model: string;
  answers: Answers<Qs>;
  usage: { input_tokens: number; output_tokens: number };
}
