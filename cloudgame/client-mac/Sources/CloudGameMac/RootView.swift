import SwiftUI

struct RootView: View {
    @EnvironmentObject private var app: AppState

    var body: some View {
        Group {
            if app.isLoggedIn {
                LobbyView()
            } else {
                LoginView()
            }
        }
        .frame(minWidth: 1024, minHeight: 680)
        .background(Color(red: 0.045, green: 0.055, blue: 0.075))
        .task { await app.start() }
    }
}
