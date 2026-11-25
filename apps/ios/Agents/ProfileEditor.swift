import SwiftUI
import UniformTypeIdentifiers

/// A profile field the filler knows, after the board's jobfields.ts.
struct ProfileField {
    let key: String
    let section: String
    let label: String
    var input: String?
    var options: [String]?
    var placeholder: String?
    var `default`: String?

    init(_ key: String, _ section: String, _ label: String, input: String? = nil, options: [String]? = nil, placeholder: String? = nil, default d: String? = nil) {
        self.key = key
        self.section = section
        self.label = label
        self.input = input
        self.options = options
        self.placeholder = placeholder
        self.default = d
    }
}

let profileFields: [ProfileField] = [
    ProfileField("first_name", "Personal", "First name"),
    ProfileField("last_name", "Personal", "Last name"),
    ProfileField("preferred_name", "Personal", "Preferred name"),
    ProfileField("pronouns", "Personal", "Pronouns", placeholder: "she/her, he/him, they/them…"),
    ProfileField("email", "Contact", "Email", input: "email"),
    ProfileField("phone", "Contact", "Phone", input: "tel"),
    ProfileField("linkedin", "Links", "LinkedIn URL", input: "url"),
    ProfileField("github", "Links", "GitHub URL", input: "url"),
    ProfileField("website", "Links", "Website / portfolio", input: "url"),
    ProfileField("twitter", "Links", "X / Twitter URL", input: "url"),
    ProfileField("address_line1", "Location", "Street address"),
    ProfileField("address_line2", "Location", "Address line 2"),
    ProfileField("city", "Location", "City"),
    ProfileField("state", "Location", "State / province"),
    ProfileField("postal_code", "Location", "ZIP / postal code"),
    ProfileField("country", "Location", "Country", placeholder: "United States"),
    ProfileField("school", "Education", "School / university"),
    ProfileField("degree", "Education", "Degree", placeholder: "Bachelor of Science"),
    ProfileField("major", "Education", "Major / field of study", placeholder: "Computer Science"),
    ProfileField("gpa", "Education", "GPA"),
    ProfileField("graduation_month", "Education", "Graduation month", options: ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"]),
    ProfileField("graduation_year", "Education", "Graduation year", input: "number", placeholder: "2026"),
    ProfileField("current_company", "Work", "Current / most recent company"),
    ProfileField("current_title", "Work", "Current / most recent title"),
    ProfileField("years_experience", "Work", "Years of experience", input: "number"),
    ProfileField("past_employers", "Work", "Past employers", placeholder: "Comma-separated, e.g. Google, Stripe"),
    ProfileField("citizenship", "Eligibility", "Citizenship", placeholder: "United States"),
    ProfileField("security_clearance", "Eligibility", "Security clearance", options: ["None", "Confidential", "Secret", "Top Secret", "Top Secret/SCI"]),
    ProfileField("over_18", "Eligibility", "18 years or older?", options: ["Yes", "No"], default: "Yes"),
    ProfileField("over_21", "Eligibility", "21 years or older?", options: ["Yes", "No"]),
    ProfileField("relocate", "Eligibility", "Willing to relocate?", options: ["Yes", "No"]),
    ProfileField("onsite", "Eligibility", "Able to work onsite / hybrid?", options: ["Yes", "No"]),
    ProfileField("non_compete", "Eligibility", "Bound by a non-compete / non-solicit?", options: ["Yes", "No"]),
    ProfileField("felony", "Eligibility", "Ever convicted of a felony?", options: ["Yes", "No"]),
    ProfileField("messaging_consent", "Eligibility", "Receive text / marketing messages?", options: ["Yes", "No"], default: "No"),
    ProfileField("start_date", "Eligibility", "Earliest start date / availability", placeholder: "June 2026, or 2 weeks notice"),
    ProfileField("salary", "Eligibility", "Desired salary", placeholder: "$120,000"),
    ProfileField("how_heard", "Eligibility", "How did you hear about us?", placeholder: "LinkedIn"),
    ProfileField("gender", "Voluntary self-identification", "Gender", options: ["Male", "Female", "Non-binary", "Decline to self-identify"], default: "Decline to self-identify"),
    ProfileField("hispanic_latino", "Voluntary self-identification", "Hispanic or Latino?", options: ["Yes", "No", "Decline to self-identify"], default: "Decline to self-identify"),
    ProfileField("race", "Voluntary self-identification", "Race / ethnicity", options: ["American Indian or Alaska Native", "Asian", "Black or African American", "Hispanic or Latino", "Native Hawaiian or Other Pacific Islander", "White", "Two or More Races", "Decline to self-identify"], default: "Decline to self-identify"),
    ProfileField("veteran", "Voluntary self-identification", "Veteran status", options: ["I am not a protected veteran", "I identify as one or more of the classifications of protected veteran", "Decline to self-identify"], default: "Decline to self-identify"),
    ProfileField("disability", "Voluntary self-identification", "Disability status", options: ["No, I do not have a disability", "Yes, I have a disability", "Decline to self-identify"], default: "Decline to self-identify"),
]

/// What the filler knows about Hanz: documents, profile fields, where he can work, and
/// answers to questions forms keep asking. Saves as he goes.
struct ProfileEditor: View {
    @Environment(AppModel.self) private var model
    @State private var p: JobProfile?
    @State private var accounts: [JobAccount] = []
    @State private var error: String?
    @State private var picking: String?
    @State private var saves = 0
    @State private var lastSave: Task<Void, Never>?

    private var sections: [String] {
        profileFields.map(\.section).reduce(into: []) { if !$0.contains($1) { $0.append($1) } }
    }

    var body: some View {
        List {
            if let error {
                Text(error).font(.inter(14)).foregroundStyle(Color.tRed).plainRow(top: 8, horizontal: 20)
            }
            if let p {
                head("Documents")
                ForEach(["resume", "cover_letter"], id: \.self) { k in document(k, p.files[k]) }
                ForEach(sections, id: \.self) { s in
                    head(s)
                    ForEach(profileFields.filter { $0.section == s }, id: \.key) { f in field(f, p) }
                }
                head("Where you can work")
                ForEach(Array(p.workAuth.enumerated()), id: \.offset) { i, w in
                    HStack(spacing: 8) {
                        CommitField(value: w.country, prompt: "Country") { v in save { $0.workAuth[i].country = v } }
                        Menu {
                            Picker("Sponsorship", selection: Binding(get: { w.sponsorship.isEmpty ? "No" : w.sponsorship }, set: { v in save { $0.workAuth[i].sponsorship = v } })) {
                                Text("No sponsorship needed").tag("No")
                                Text("Needs sponsorship").tag("Yes")
                            }
                        } label: {
                            choice(w.sponsorship == "Yes" ? "Needs sponsorship" : "No sponsorship")
                        }
                        remove { save { $0.workAuth.remove(at: i) } }
                    }
                    .plainRow(top: 4, bottom: 4, horizontal: 20)
                }
                add("Add country") { self.p?.workAuth.append(.init(country: "", sponsorship: "No")) }
                head("Saved answers")
                ForEach(Array(p.customAnswers.enumerated()), id: \.offset) { i, a in
                    HStack(alignment: .top, spacing: 8) {
                        VStack(spacing: 6) {
                            CommitField(value: a.question, prompt: "Question") { v in save { $0.customAnswers[i].question = v } }
                            CommitField(value: a.answer, prompt: "Answer", multiline: true) { v in save { $0.customAnswers[i].answer = v } }
                        }
                        remove { save { $0.customAnswers.remove(at: i) } }
                    }
                    .plainRow(top: 6, bottom: 6, horizontal: 20)
                }
                add("Add answer") { self.p?.customAnswers.append(.init(question: "", answer: "")) }
                if !accounts.isEmpty {
                    head("Workday accounts")
                    ForEach(accounts, id: \.host) { a in
                        HStack(spacing: 12) {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(String(a.host.split(separator: ".").first ?? "")).font(.inter(15, .medium)).foregroundStyle(Color.text1)
                                Text(a.email).font(.inter(14)).foregroundStyle(Color.text3)
                            }
                            Spacer(minLength: 0)
                            Button {
                                UIPasteboard.general.string = a.password
                                model.show("Password copied")
                            } label: {
                                Label("Copy password", systemImage: "doc.on.doc").font(.inter(14, .medium)).foregroundStyle(Color.text1)
                            }
                            .buttonStyle(.plain)
                        }
                        .plainRow(top: 6, bottom: 6, horizontal: 20)
                    }
                }
            }
        }
        .plainList()
        .scrollDismissesKeyboard(.interactively)
        .task {
            do {
                guard let api = model.api else { return }
                let r = try await api.jobProfile()
                p = r.profile
                accounts = r.accounts ?? []
            } catch {
                if let msg = model.handleError(error) {
                    self.error = msg
                }
            }
        }
        .fileImporter(isPresented: Binding(get: { picking != nil }, set: { if !$0 { picking = nil } }),
                      allowedContentTypes: [.pdf, UTType(filenameExtension: "doc") ?? .data, UTType(filenameExtension: "docx") ?? .data]) { result in
            guard let key = picking, case .success(let url) = result else { return }
            let scoped = url.startAccessingSecurityScopedResource()
            defer { if scoped { url.stopAccessingSecurityScopedResource() } }
            guard let data = try? Data(contentsOf: url) else { return }
            let type = UTType(filenameExtension: url.pathExtension)?.preferredMIMEType ?? "application/pdf"
            save { $0.files[key] = JobFile(name: url.lastPathComponent, type: type, size: data.count, data: data.base64EncodedString()) }
        }
    }

    /// Changes the profile and saves it; files already on the server go without their bytes.
    /// Each save sends the whole profile, so they go one at a time, in order, and only the
    /// newest reply is shown: an older one landing late would put back what was just typed.
    private func save(_ change: (inout JobProfile) -> Void) {
        guard var next = p else { return }
        change(&next)
        p = next
        saves += 1
        let mine = saves
        let before = lastSave
        lastSave = Task {
            await before?.value
            do {
                guard let api = model.api else { return }
                let saved = try await api.saveJobProfile(next)
                if mine == saves {
                    p = saved
                    error = nil
                }
            } catch {
                if let msg = model.handleError(error) {
                    self.error = msg
                }
            }
        }
    }

    private func head(_ title: String) -> some View {
        Text(title).font(.inter(14, .medium)).foregroundStyle(Color.text1)
            .plainRow(top: 24, bottom: 8, horizontal: 20)
    }

    private func document(_ key: String, _ file: JobFile?) -> some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 2) {
                Text(key == "resume" ? "Resume" : "Cover letter").font(.inter(14)).foregroundStyle(Color.text3)
                Text(file?.name ?? "None").font(.inter(16)).foregroundStyle(file == nil ? Color.text4 : Color.text1).lineLimit(1)
            }
            Spacer(minLength: 0)
            Button(file == nil ? "Upload" : "Replace") { picking = key }
                .buttonStyle(.plain).font(.inter(14, .medium)).foregroundStyle(Color.text1)
            if file != nil { remove { save { $0.files[key] = nil } } }
        }
        .plainRow(top: 6, bottom: 6, horizontal: 20)
    }

    @ViewBuilder private func field(_ f: ProfileField, _ p: JobProfile) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(f.label).font(.inter(14)).foregroundStyle(Color.text3)
            if let options = f.options {
                let value = p.profile[f.key] ?? f.default ?? ""
                Menu {
                    Picker(f.label, selection: Binding(get: { value }, set: { v in save { $0.profile[f.key] = v } })) {
                        Text("Not set").tag("")
                        ForEach(options, id: \.self) { Text($0).tag($0) }
                    }
                } label: {
                    HStack {
                        Text(value.isEmpty ? "Not set" : value).font(.inter(16)).foregroundStyle(value.isEmpty ? Color.text4 : Color.text1).lineLimit(1)
                        Spacer(minLength: 0)
                        Image(systemName: "chevron.up.chevron.down").font(.system(size: 11, weight: .semibold)).foregroundStyle(Color.text4)
                    }
                    .padding(.horizontal, 14)
                    .frame(height: 44)
                    .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
                }
            } else {
                CommitField(value: p.profile[f.key] ?? "", prompt: f.placeholder ?? "", input: f.input) { v in save { $0.profile[f.key] = v } }
            }
        }
        .plainRow(top: 6, bottom: 6, horizontal: 20)
    }

    private func choice(_ text: String) -> some View {
        HStack(spacing: 6) {
            Text(text).font(.inter(14, .medium)).foregroundStyle(Color.text2).lineLimit(1)
            Image(systemName: "chevron.up.chevron.down").font(.system(size: 10, weight: .semibold)).foregroundStyle(Color.text4)
        }
        .padding(.horizontal, 12)
        .frame(height: 44)
        .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
    }

    private func remove(_ action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: "trash").font(.system(size: 14, weight: .medium)).foregroundStyle(Color.text3)
                .frame(width: 36, height: 44).contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel("Remove")
    }

    private func add(_ title: String, _ action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Label(title, systemImage: "plus").font(.inter(14, .medium)).foregroundStyle(Color.text3)
                .frame(height: 40).contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .plainRow(horizontal: 20)
    }
}

/// A text field that saves when you leave it or press return.
struct CommitField: View {
    let value: String
    let prompt: String
    var input: String?
    var multiline = false
    let commit: (String) -> Void
    @State private var text = ""
    @FocusState private var focused: Bool

    var body: some View {
        TextField("", text: $text, prompt: Text(prompt).foregroundStyle(Color.text4), axis: multiline ? .vertical : .horizontal)
            .font(.inter(16)).foregroundStyle(Color.text1)
            .lineLimit(multiline ? 2...6 : 1...1)
            .keyboardType(input == "email" ? .emailAddress : input == "tel" ? .phonePad : input == "url" ? .URL : input == "number" ? .numberPad : .default)
            .textInputAutocapitalization(["email", "url"].contains(input ?? "") ? .never : .sentences)
            .autocorrectionDisabled(input != nil)
            .focused($focused)
            .submitLabel(.done)
            .onSubmit { focused = false }
            .padding(.horizontal, 14)
            .padding(.vertical, 11)
            .frame(minHeight: 44)
            .background(Color.bg1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.line2))
            .onAppear { text = value }
            .onChange(of: value) { if !focused { text = value } }
            .onChange(of: focused) { if !focused && text != value { commit(text) } }
    }
}
