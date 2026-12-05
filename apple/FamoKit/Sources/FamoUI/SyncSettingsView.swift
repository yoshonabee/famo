import FamoKit
import SwiftUI

/// Configures the self-hosted sync Worker. The URL and account are saved to
/// `famo-sync.json`; credentials go to the Keychain.
public struct SyncSettingsView: View {
    @Bindable var model: AppModel
    @State private var url = ""
    @State private var account = "personal"
    @State private var clientID = ""
    @State private var clientSecret = ""
    @State private var token = ""
    @State private var message: String?
    @State private var failed = false

    public init(model: AppModel) { self.model = model }

    private var isLoopback: Bool { SyncConfiguration(url: url, account: account).isLoopback }

    public var body: some View {
        Form {
            Section {
                TextField(L10n.syncURL, text: $url, prompt: Text(verbatim: "https://sync.example.com"))
                    .famoPlainTextInput()
                    .famoURLKeyboard()
                TextField(L10n.syncAccount, text: $account)
                    .famoPlainTextInput()
            } footer: {
                Text(L10n.syncSetupIntro)
            }

            Section {
                if isLoopback {
                    SecureField(text: $token) { Text(verbatim: "LOCAL_SYNC_TOKEN") }
                } else {
                    TextField(L10n.syncClientID, text: $clientID).famoPlainTextInput()
                    SecureField(L10n.syncClientSecret, text: $clientSecret)
                }
            } footer: {
                Text(L10n.syncCredentialsDescription)
            }

            Section {
                Button(L10n.save, action: save)
                    .disabled(url.trimmingCharacters(in: .whitespaces).isEmpty)
                if let message {
                    Text(message).foregroundStyle(failed ? .red : .secondary)
                }
            }

            if model.syncConfiguration != nil {
                Section {
                    LabeledContent {
                        SyncIndicatorView(indicator: model.indicator)
                    } label: {
                        Text(model.lastSuccessfulSync.map {
                            L10n.syncLastSuccessfulAt($0.formatted(.relative(presentation: .named)))
                        } ?? L10n.syncNotYetSuccessful)
                    }
                    Text(L10n.syncUnsyncedCount(model.syncStatus.pending))
                    if !model.syncStatus.conflicts.isEmpty || model.syncStatus.collections?.conflict != nil {
                        Text(L10n.syncStatusConflict).foregroundStyle(.red)
                    }
                    ForEach(model.syncRejectionMessages, id: \.self) { message in
                        Text(message).foregroundStyle(.red).font(.footnote)
                    }
                    if let resync = model.syncResyncMessage {
                        Text(resync).foregroundStyle(.secondary).font(.footnote)
                    }
                    if let error = model.lastError {
                        Text(error).foregroundStyle(.red).font(.footnote)
                    }
                    Button(L10n.syncNow) { model.syncNow() }
                }
            }
        }
        .navigationTitle(L10n.syncSettings)
        .onAppear(perform: load)
    }

    private func load() {
        if let configuration = model.syncConfiguration {
            url = configuration.url
            account = configuration.account
        }
        clientID = model.credential(SyncCredentialName.accessClientID)
        clientSecret = model.credential(SyncCredentialName.accessClientSecret)
        token = model.credential(SyncCredentialName.bearerToken)
    }

    private func save() {
        let configuration = SyncConfiguration(url: url.trimmingCharacters(in: .whitespaces), account: account)
        var secrets = [SyncCredentialName.bearerToken: token]
        if !isLoopback {
            secrets = [SyncCredentialName.accessClientID: clientID, SyncCredentialName.accessClientSecret: clientSecret]
        }
        do {
            try model.saveSync(configuration: configuration, secrets: secrets)
            failed = false
            message = L10n.syncSettingsSavedNow
        } catch {
            failed = true
            message = "\(L10n.syncSettingsSaveFailed) \(error.localizedDescription)"
        }
    }
}
