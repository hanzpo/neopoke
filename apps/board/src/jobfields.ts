// The profile fields the filler knows, from the Job Form Autofill extension's schema
// (apps/agent/internal/jobs/autofill/schema.js): what the profile form asks for.
export type ProfileField = {
  key: string;
  section: string;
  label: string;
  input?: string;
  options?: string[];
  placeholder?: string;
  default?: string;
};

export const PROFILE_FIELDS: ProfileField[] = [
  {
    key: "first_name",
    section: "Personal",
    label: "First name",
  },
  {
    key: "last_name",
    section: "Personal",
    label: "Last name",
  },
  {
    key: "preferred_name",
    section: "Personal",
    label: "Preferred name",
  },
  {
    key: "pronouns",
    section: "Personal",
    label: "Pronouns",
    placeholder: "she/her, he/him, they/them…",
  },
  {
    key: "email",
    section: "Contact",
    label: "Email",
    input: "email",
  },
  {
    key: "phone",
    section: "Contact",
    label: "Phone",
    input: "tel",
  },
  {
    key: "linkedin",
    section: "Links",
    label: "LinkedIn URL",
    input: "url",
  },
  {
    key: "github",
    section: "Links",
    label: "GitHub URL",
    input: "url",
  },
  {
    key: "website",
    section: "Links",
    label: "Website / portfolio",
    input: "url",
  },
  {
    key: "twitter",
    section: "Links",
    label: "X / Twitter URL",
    input: "url",
  },
  {
    key: "preferred_locations",
    section: "Location",
    label: "Where you'd like to work",
    placeholder: "Anywhere; New York or the Bay Area preferred",
  },
  {
    key: "address_line1",
    section: "Location",
    label: "Street address",
  },
  {
    key: "address_line2",
    section: "Location",
    label: "Address line 2",
  },
  {
    key: "city",
    section: "Location",
    label: "City",
  },
  {
    key: "state",
    section: "Location",
    label: "State / province",
  },
  {
    key: "postal_code",
    section: "Location",
    label: "ZIP / postal code",
  },
  {
    key: "country",
    section: "Location",
    label: "Country",
    placeholder: "United States",
  },
  {
    key: "school",
    section: "Education",
    label: "School / university",
  },
  {
    key: "degree",
    section: "Education",
    label: "Degree",
    placeholder: "Bachelor of Science",
  },
  {
    key: "major",
    section: "Education",
    label: "Major / field of study",
    placeholder: "Computer Science",
  },
  {
    key: "gpa",
    section: "Education",
    label: "GPA",
  },
  {
    key: "graduation_month",
    section: "Education",
    label: "Graduation month",
    options: ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"],
  },
  {
    key: "graduation_year",
    section: "Education",
    label: "Graduation year",
    input: "number",
    placeholder: "2026",
  },
  {
    key: "current_company",
    section: "Work",
    label: "Current / most recent company",
  },
  {
    key: "current_title",
    section: "Work",
    label: "Current / most recent title",
  },
  {
    key: "years_experience",
    section: "Work",
    label: "Years of experience",
    input: "number",
  },
  {
    key: "past_employers",
    section: "Work",
    label: "Past employers",
    placeholder: "Comma-separated, e.g. Google, Stripe",
  },
  {
    key: "citizenship",
    section: "Eligibility",
    label: "Citizenship",
    placeholder: "United States",
  },
  {
    key: "security_clearance",
    section: "Eligibility",
    label: "Security clearance",
    options: ["None", "Confidential", "Secret", "Top Secret", "Top Secret/SCI"],
  },
  {
    key: "over_18",
    section: "Eligibility",
    label: "18 years or older?",
    options: ["Yes", "No"],
    default: "Yes",
  },
  {
    key: "over_21",
    section: "Eligibility",
    label: "21 years or older?",
    options: ["Yes", "No"],
  },
  {
    key: "relocate",
    section: "Eligibility",
    label: "Willing to relocate?",
    options: ["Yes", "No"],
  },
  {
    key: "onsite",
    section: "Eligibility",
    label: "Able to work onsite / hybrid?",
    options: ["Yes", "No"],
  },
  {
    key: "non_compete",
    section: "Eligibility",
    label: "Bound by a non-compete / non-solicit?",
    options: ["Yes", "No"],
  },
  {
    key: "felony",
    section: "Eligibility",
    label: "Ever convicted of a felony?",
    options: ["Yes", "No"],
  },
  {
    key: "messaging_consent",
    section: "Eligibility",
    label: "Receive text / marketing messages?",
    options: ["Yes", "No"],
    default: "No",
  },
  {
    key: "start_date",
    section: "Eligibility",
    label: "Earliest start date / availability",
    placeholder: "June 2026, or 2 weeks notice",
  },
  {
    key: "salary",
    section: "Eligibility",
    label: "Desired salary",
    placeholder: "$120,000",
  },
  {
    key: "how_heard",
    section: "Eligibility",
    label: "How did you hear about us?",
    placeholder: "LinkedIn",
  },
  {
    key: "gender",
    section: "Voluntary self-identification",
    label: "Gender",
    options: ["Male", "Female", "Non-binary", "Decline to self-identify"],
    default: "Decline to self-identify",
  },
  {
    key: "hispanic_latino",
    section: "Voluntary self-identification",
    label: "Hispanic or Latino?",
    options: ["Yes", "No", "Decline to self-identify"],
    default: "Decline to self-identify",
  },
  {
    key: "race",
    section: "Voluntary self-identification",
    label: "Race / ethnicity",
    options: [
      "American Indian or Alaska Native",
      "Asian",
      "Black or African American",
      "Hispanic or Latino",
      "Native Hawaiian or Other Pacific Islander",
      "White",
      "Two or More Races",
      "Decline to self-identify",
    ],
    default: "Decline to self-identify",
  },
  {
    key: "veteran",
    section: "Voluntary self-identification",
    label: "Veteran status",
    options: [
      "I am not a protected veteran",
      "I identify as one or more of the classifications of protected veteran",
      "Decline to self-identify",
    ],
    default: "Decline to self-identify",
  },
  {
    key: "disability",
    section: "Voluntary self-identification",
    label: "Disability status",
    options: ["No, I do not have a disability", "Yes, I have a disability", "Decline to self-identify"],
    default: "Decline to self-identify",
  },
];
