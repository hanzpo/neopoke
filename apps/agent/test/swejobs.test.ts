import { test } from "node:test";
import assert from "node:assert/strict";
import {
  ago,
  backoffMinutes,
  boardRequests,
  metaDocId,
  metaLsd,
  metaScripts,
  canonicalKey,
  identity,
  normCompany,
  parseBoard,
  parseNuft,
  parseSimplify,
  gradOnly,
  titleWanted,
  workdayPosted,
} from "../src/recipes/swejobs-sources.ts";

test("titleWanted keeps software/quant internships and drops everything else", () => {
  for (const t of [
    "Software Engineering Intern, iOS",
    "Software Engineer Internship, Frontend",
    "Quantitative Trader Intern",
    "Machine Learning Engineer Intern (Summer 2027)",
    "Software Engineering Intern, 2028 Grads",
    "SWE Co-op - Winter 2027",
  ])
    assert.equal(titleWanted(t), true, t);
  for (const t of [
    "Software Engineer, International", // not an internship
    "Internal Tools Engineer",
    "Software Engineering Intern (Summer 2026)", // last cycle
    "Hardware Engineering Intern",
    "Product Designer, Internship",
    "Marketing Intern",
    "University Grad | Customer Experience Associate",
  ])
    assert.equal(titleWanted(t), false, t);
});

test("gradOnly drops master's/PhD-only roles and keeps ones open to undergrads", () => {
  for (const t of [
    "2027 Summer Intern, MS/PhD, Software Engineer, Onboard Developer Platform",
    "Research Scientist Intern, Robotics - Meta Superintelligence Labs (PhD)",
    "PhD Data Scientist, Intern",
    "Master's Machine Learning Internship 2027 (USA)",
    "Data Scientist Product MS Intern, 2027",
    "Firmware Engineer Intern - M.S. - Summer 2027",
    "Software Engineering Intern (Ph.D.)",
    "Machine Learning Intern, Masters",
  ])
    assert.equal(gradOnly(t), true, t);
  for (const t of [
    "Forward Deployed Engineering Intern, BS/MS, 2027",
    "2027 Summer Intern, BS, Software Engineering, Labeling",
    "Software Engineering Intern (Bachelor's/Master's)",
    "Software Engineering Intern, 2028 Grads",
    "Systems Engineer Intern",
    "Platform Engineer Intern, Messaging",
  ])
    assert.equal(gradOnly(t), false, t);
  assert.equal(titleWanted("PhD Research Intern - Programming Systems"), false);
});

test("parseSimplify drops listings tagged for graduate degrees only", () => {
  const base = {
    active: true,
    is_visible: true,
    terms: ["Summer 2027"],
    category: "Software",
    date_posted: 1790000000,
    locations: ["NYC"],
  };
  const ps = parseSimplify(
    JSON.stringify([
      {
        ...base,
        company_name: "Rivian",
        title: "Software Engineer Intern Co-op - Applied AI",
        url: "https://a.example/1",
        degrees: ["Master's", "PhD"],
      },
      { ...base, company_name: "Ramp", title: "Software Engineer Intern", url: "https://a.example/2", degrees: ["Bachelor's", "Master's"] },
      { ...base, company_name: "Hex", title: "Product Engineer Intern", url: "https://a.example/3", degrees: [] },
    ]),
  );
  assert.deepEqual(
    ps.map((p) => p.company),
    ["Ramp", "Hex"],
  );
});

test("canonicalKey folds the same job across lists and tracking params", () => {
  assert.equal(canonicalKey("https://boards.greenhouse.io/stripe/jobs/123456?gh_src=abc"), "gh:123456");
  assert.equal(canonicalKey("https://stripe.com/jobs/listing/x?gh_jid=123456"), "gh:123456");
  assert.equal(
    canonicalKey("https://jobs.ashbyhq.com/ramp/b66be397-240b-41a6-9b05-493299b270a9?utm_source=simplify"),
    "ashby:b66be397-240b-41a6-9b05-493299b270a9",
  );
  assert.equal(canonicalKey("https://jobs.lever.co/palantir/abc-def/apply"), "lever:abc-def");
  assert.equal(canonicalKey("https://example.com/careers/42/?utm_campaign=x&id=7"), "url:example.com/careers/42?id=7");
});

test("normCompany and identity ignore suffixes, punctuation and spacing", () => {
  assert.equal(normCompany("Citadel LLC"), "citadel");
  assert.equal(normCompany("The D. E. Shaw Group"), "d e shaw");
  assert.equal(
    identity({ company: "Ramp Inc.", title: "Software  Engineering Intern" }),
    identity({ company: "ramp", title: "software engineering intern" }),
  );
});

test("parseBoard reads Ashby, Greenhouse and Lever shapes", () => {
  const ashby = parseBoard(
    { name: "Ramp", ats: "ashby", slug: "ramp" },
    JSON.stringify({
      jobs: [
        {
          title: "Software Engineering Intern, iOS",
          jobUrl: "https://jobs.ashbyhq.com/ramp/b66",
          location: "New York",
          publishedAt: "2026-09-24T01:01:49.394+00:00",
          isListed: true,
        },
        { title: "Senior Product Marketing Manager", jobUrl: "https://jobs.ashbyhq.com/ramp/cdc", publishedAt: "2026-08-06T19:42:50Z" },
        { title: "Software Engineering Intern, Hidden", jobUrl: "https://jobs.ashbyhq.com/ramp/zzz", isListed: false },
      ],
    }),
  );
  assert.deepEqual(ashby, [
    {
      company: "Ramp",
      title: "Software Engineering Intern, iOS",
      location: "New York",
      url: "https://jobs.ashbyhq.com/ramp/b66",
      postedAt: "2026-09-24T01:01:49.394Z",
      source: "ashby:ramp",
    },
  ]);
  const gh = parseBoard(
    { name: "Stripe", ats: "greenhouse", slug: "stripe" },
    JSON.stringify({
      jobs: [
        {
          title: "Software Engineer, Intern",
          absolute_url: "https://stripe.com/jobs?gh_jid=1",
          location: { name: "Toronto" },
          first_published: "2026-09-01T00:00:00-04:00",
        },
      ],
    }),
  );
  assert.equal(gh[0].postedAt, "2026-09-01T04:00:00.000Z");
  const lever = parseBoard(
    { name: "Palantir", ats: "lever", slug: "palantir" },
    JSON.stringify([
      {
        text: "Software Engineer Intern - Infrastructure",
        hostedUrl: "https://jobs.lever.co/palantir/x",
        categories: { location: "New York, NY" },
        createdAt: 1790000000000,
      },
    ]),
  );
  assert.equal(lever[0].location, "New York, NY");
});

test("parseBoard builds Workday links and relative dates", () => {
  const now = new Date("2026-09-24T12:00:00Z");
  const wd = parseBoard(
    { name: "Nvidia", ats: "workday", url: "https://nvidia.wd5.myworkdayjobs.com/wday/cxs/nvidia/NVIDIAExternalCareerSite/jobs" },
    JSON.stringify({
      jobPostings: [
        {
          title: "Software Engineering Intern - Summer 2027",
          externalPath: "/job/US-CA-Santa-Clara/Software-Intern_JR1",
          locationsText: "Santa Clara, CA",
          postedOn: "Posted Today",
        },
      ],
    }),
    now,
  );
  assert.equal(wd[0].url, "https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite/job/US-CA-Santa-Clara/Software-Intern_JR1");
  assert.equal(wd[0].postedAt, now.toISOString());
  assert.equal(workdayPosted("Posted 3 Days Ago", now), "2026-09-21T12:00:00.000Z");
  assert.equal(workdayPosted("Posted 30+ Days Ago", now), "2026-08-25T12:00:00.000Z");
});

test("parseSimplify keeps current-cycle software/quant listings only", () => {
  const rows = parseSimplify(
    JSON.stringify([
      {
        company_name: "Google",
        title: "Software Engineering Intern",
        active: true,
        is_visible: true,
        terms: ["Summer 2027"],
        category: "Software",
        url: "https://g.co/1",
        locations: ["NYC"],
        date_posted: 1790000000,
      },
      {
        company_name: "Google",
        title: "SWE Intern",
        active: true,
        is_visible: true,
        terms: ["Summer 2026"],
        category: "Software",
        url: "https://g.co/2",
      },
      {
        company_name: "Google",
        title: "Hardware Intern",
        active: true,
        is_visible: true,
        terms: ["Summer 2027"],
        category: "Hardware",
        url: "https://g.co/3",
      },
      {
        company_name: "Google",
        title: "SWE Intern",
        active: false,
        is_visible: true,
        terms: ["Winter 2027"],
        category: "Software",
        url: "https://g.co/4",
      },
      {
        company_name: "DraftKings",
        title: "Analytics Intern",
        active: true,
        is_visible: true,
        terms: ["Summer 2027"],
        category: "AI/ML/Data",
        url: "https://d.co/6",
      },
      {
        company_name: "Citadel",
        title: "Quant Research Intern",
        active: true,
        is_visible: true,
        terms: ["Winter 2027"],
        category: "Quant",
        url: "https://c.co/5",
      },
    ]),
  );
  assert.deepEqual(
    rows.map((r) => r.url),
    ["https://g.co/1", "https://c.co/5"],
  );
  assert.equal(rows[0].postedAt, new Date(1790000000 * 1000).toISOString());
});

test("parseNuft reads open links and skips closed and hardware rows", () => {
  const md = `## Citadel
|Role|Links|
|-------|-------|
|QR|[✅ Summer](https://citadel.com/qr) [❌ Winter](https://citadel.com/closed)|
|HW|[✅](https://citadel.com/hw)|
## Contributing
|QR|[✅](https://x.com)|`;
  assert.deepEqual(
    parseNuft(md).map((p) => [p.company, p.title, p.url]),
    [["Citadel", "Quant Research Intern (Summer)", "https://citadel.com/qr"]],
  );
});

test("ago is minutes, then hours, then a date", () => {
  const now = new Date("2026-09-24T12:00:00Z");
  assert.equal(ago("2026-09-24T11:56:00Z", now), "posted 4m ago");
  assert.equal(ago("2026-09-24T02:00:00Z", now), "posted 10h ago");
  assert.equal(ago("2026-09-01T12:00:00Z", now), "posted Sep 1");
  assert.equal(ago(null, now), "");
});

test("parseBoard reads Jane Street by availability, Citadel sitemaps and RSS feeds", () => {
  const js = parseBoard(
    { name: "Jane Street", ats: "janestreet", url: "https://www.janestreet.com/jobs/main.json" },
    JSON.stringify([
      { id: 1, position: "Software Engineer", availability: "Summer Internship", city: "NYC" },
      { id: 2, position: "Software Engineer", availability: "Full-Time: New Grad", city: "NYC" },
      { id: 3, position: "Software Engineer", availability: "Winter Co-Op", city: "NYC" },
    ]),
  );
  assert.deepEqual(
    js.map((p) => p.title),
    ["Software Engineer (Summer Internship)", "Software Engineer (Winter Co-Op)"],
  );
  const cit = parseBoard(
    { name: "Citadel", ats: "sitemap", url: "https://www.citadel.com/career-sitemap.xml" },
    `<urlset><url><loc>https://www.citadel.com/careers/details/software-engineer-intern-us/</loc><lastmod>2026-09-20T10:00:00+00:00</lastmod></url>
     <url><loc>https://www.citadel.com/careers/details/accountant-us/</loc></url><url><loc>https://www.citadel.com/careers/</loc></url></urlset>`,
  );
  assert.deepEqual(
    cit.map((p) => [p.title, p.postedAt]),
    [["Software Engineer Intern Us", "2026-09-20T10:00:00.000Z"]],
  );
  const rss = parseBoard(
    { name: "Two Sigma", ats: "rss", url: "https://careers.twosigma.com/feed/" },
    `<rss><channel><title>careers</title><item><title><![CDATA[Software Engineering Intern]]></title><description><![CDATA[United States New York]]></description><link>https://careers.twosigma.com/careers/JobDetail/x/1</link><pubDate>Tue, 04 Nov 2025 00:00:00 +0000</pubDate></item></channel></rss>`,
  );
  assert.deepEqual(
    rss.map((p) => [p.title, p.url, p.location]),
    [["Software Engineering Intern", "https://careers.twosigma.com/careers/JobDetail/x/1", "United States New York"]],
  );
});

test("paged boards request every page", () => {
  const wd = boardRequests({
    name: "Nvidia",
    ats: "workday",
    url: "https://nvidia.wd5.myworkdayjobs.com/wday/cxs/nvidia/Site/jobs",
    pages: 3,
  });
  assert.deepEqual(
    wd.map((r) => JSON.parse(r.body!).offset),
    [0, 20, 40],
  );
  const ef = boardRequests({
    name: "Microsoft",
    ats: "eightfold",
    url: "https://x.com/api/pcsx/search?domain=microsoft.com&query=intern&start=0",
    pages: 2,
  });
  assert.deepEqual(
    ef.map((r) => r.url.split("start=")[1]),
    ["0", "10"],
  );
});

test("Meta: token, script and doc_id extraction, and the GraphQL result shape", () => {
  const html = `<script src="https://static.xx.fbcdn.net/rsrc.php/v4/a.js?_nc_x=1&amp;y=2"></script>["LSD",[],{"token":"AdQ7u89R"},323]`;
  assert.equal(metaLsd(html), "AdQ7u89R");
  assert.deepEqual(metaScripts(html), ["https://static.xx.fbcdn.net/rsrc.php/v4/a.js?_nc_x=1&y=2"]);
  assert.equal(
    metaDocId(
      `__d("CareersJobSearchResultsDataQuery_candidate_portalRelayOperation",[],(function(t,n,r,o,a,i){a.exports="27506805582236862"}),null);`,
    ),
    "27506805582236862",
  );
  const rows = parseBoard(
    { name: "Meta", ats: "meta" },
    JSON.stringify({
      data: {
        job_search_with_featured_jobs: {
          all_jobs: [
            { id: "1609178343953401", title: "Production Engineering Intern", locations: ["Bellevue, WA", "Menlo Park, CA"] },
            { id: "1024630157203455", title: "Program Manager, International Testing", locations: ["Menlo Park, CA"] },
          ],
        },
      },
    }) + '\n{"extensions":{}}',
  );
  assert.deepEqual(
    rows.map((r) => [r.title, r.url, r.location]),
    [["Production Engineering Intern", "https://www.metacareers.com/jobs/1609178343953401/", "Bellevue, WA; Menlo Park, CA"]],
  );
});

test("429 backoff doubles from 5 minutes and caps at an hour", () => {
  assert.deepEqual([1, 2, 3, 4, 5, 9].map(backoffMinutes), [5, 10, 20, 40, 60, 60]);
});
