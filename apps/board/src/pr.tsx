// A Claude task's pull request: a chip for cards, a button for the panel's bar, and the
// panel sidebar's details. The icon's colour is the PR's state, as on GitHub.
import { Check, Clock, GitBranch, GitMerge, GitPullRequest, X } from "@phosphor-icons/react";
import type { KeyboardEvent, MouseEvent } from "react";
import type { PullRequest } from "./api.ts";

const STATE = { open: "Open", draft: "Draft", merged: "Merged", closed: "Closed" };
const CHECKS = { passing: "Checks passing", failing: "Checks failing", pending: "Checks running" };

/** Checks only matter while the PR can still merge. */
const liveChecks = (pr: PullRequest) => (pr.state === "merged" || pr.state === "closed" ? undefined : pr.checks);

export function prWords(pr: PullRequest) {
  const checks = liveChecks(pr);
  return [pr.state && STATE[pr.state], checks && CHECKS[checks]].filter(Boolean).join(" · ");
}

export function PRIcon({ pr, size = 12 }: { pr: PullRequest; size?: number }) {
  const Icon = pr.state === "merged" ? GitMerge : GitPullRequest;
  return <Icon size={size} weight="bold" className={`pr-icon pr-${pr.state ?? "unknown"}`} aria-hidden />;
}

export function ChecksIcon({ pr, size = 12 }: { pr: PullRequest; size?: number }) {
  const checks = liveChecks(pr);
  if (!checks) return null;
  const Icon = checks === "passing" ? Check : checks === "failing" ? X : Clock;
  return <Icon size={size} weight="bold" className={`checks-icon checks-${checks}`} aria-label={CHECKS[checks]} />;
}

/** For a card, which is itself a button: a span that opens the PR, since links can't nest in buttons. */
export function PRChip({ pr }: { pr: PullRequest }) {
  const open = (e: MouseEvent | KeyboardEvent) => {
    e.stopPropagation();
    e.preventDefault();
    window.open(pr.url, "_blank", "noreferrer");
  };
  return (
    <span
      role="link"
      tabIndex={0}
      className="pill pr-chip"
      title={[`${pr.repo}#${pr.number}`, pr.title, prWords(pr)].filter(Boolean).join("\n")}
      onClick={open}
      onKeyDown={(e) => (e.key === "Enter" || e.key === " ") && open(e)}
    >
      <PRIcon pr={pr} />#{pr.number}
      <ChecksIcon pr={pr} />
    </span>
  );
}

export function PRButton({ pr }: { pr: PullRequest }) {
  return (
    <a className="btn btn-secondary pr-btn" href={pr.url} target="_blank" rel="noreferrer" title={`Open ${pr.repo}#${pr.number} on GitHub`}>
      <PRIcon pr={pr} size={14} />
      <span className="btn-label">#{pr.number}</span>
      <ChecksIcon pr={pr} />
    </a>
  );
}

export function PRDetails({ pr }: { pr: PullRequest }) {
  const words = prWords(pr);
  return (
    <div className="pr-details">
      <a href={pr.url} target="_blank" rel="noreferrer" className="pr-link">
        <PRIcon pr={pr} size={14} />
        <span>{pr.title ?? `${pr.repo}#${pr.number}`}</span>
      </a>
      <span className="muted">
        {pr.repo}#{pr.number}
        {words && ` · ${words}`}
      </span>
      {pr.branch && (
        <span className="pr-branch mono">
          <GitBranch size={12} />
          {pr.branch}
        </span>
      )}
    </div>
  );
}
