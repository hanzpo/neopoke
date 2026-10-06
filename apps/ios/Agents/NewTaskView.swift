import SwiftUI

struct NewTaskView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var goal = ""
    @State private var kind = "auto"
    @State private var host = "ec2"
    @State private var cwd = ""
    @State private var error: String?
    @State private var busy = false

    var body: some View {
        NavigationStack {
            Form {
                Section("What should get done?") {
                    TextField("Describe the outcome and what done looks like.", text: $goal, axis: .vertical).lineLimit(4...10)
                }
                Section("Run as") {
                    Picker("Run as", selection: $kind) {
                        Text("Let Jev decide").tag("auto")
                        Text("Quick job").tag("ephemeral")
                        Text("Claude").tag("durable")
                    }
                    .pickerStyle(.inline)
                    .labelsHidden()
                }
                if kind != "ephemeral" {
                    Section("Where") {
                        Picker("Host", selection: $host) {
                            Label("EC2", systemImage: "cloud").tag("ec2")
                            Label("Mac", systemImage: "laptopcomputer").tag("mac")
                        }
                        .pickerStyle(.segmented)
                        TextField(host == "mac" ? "~/projects/…" : "/home/ubuntu/projects/…", text: $cwd)
                            .font(.system(.body, design: .monospaced))
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                    }
                }
                if let error { Text(error).foregroundStyle(Color.gRed) }
            }
            .scrollContentBackground(.hidden)
            .background(Color.bg)
            .navigationTitle("New task")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Cancel") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Start") { start() }
                        .fontWeight(.semibold)
                        .disabled(busy || goal.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
        }
    }

    private func start() {
        busy = true
        Task {
            let err = await model.run { api in
                _ = try await api.create(
                    goal: goal.trimmingCharacters(in: .whitespacesAndNewlines),
                    kind: kind == "auto" ? nil : kind,
                    host: host,
                    cwd: cwd.isEmpty ? nil : cwd
                )
            }
            busy = false
            if let err { error = err } else { dismiss() }
        }
    }
}
