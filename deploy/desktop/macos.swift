import Cocoa

final class RowsetApp: NSObject, NSApplicationDelegate {
    var status: NSStatusItem!
    var stopping = false
    var seenRunning = false
    var missing = 0
    var executable: URL { Bundle.main.bundleURL.appendingPathComponent("Contents/Resources/rowset") }

    // Draw the Rowset mark as a template so macOS handles light/dark menu bars
    // and selection highlighting. Vector drawing stays sharp on Retina screens.
    private func menuBarIcon() -> NSImage {
        let image = NSImage(size: NSSize(width: 18, height: 18), flipped: false) { _ in
            NSColor.black.setFill()
            for rect in [
                NSRect(x: 1, y: 13, width: 16, height: 3),
                NSRect(x: 1, y: 7.5, width: 10, height: 3),
                NSRect(x: 13, y: 7.5, width: 4, height: 3),
                NSRect(x: 1, y: 2, width: 16, height: 3),
            ] {
                NSBezierPath(roundedRect: rect, xRadius: 1.5, yRadius: 1.5).fill()
            }
            return true
        }
        image.isTemplate = true
        image.accessibilityDescription = "Rowset"
        return image
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        status = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        if let button = status.button {
            button.image = menuBarIcon()
            button.imagePosition = .imageOnly
            button.toolTip = "Rowset"
            button.setAccessibilityLabel("Rowset")
        }
        let menu = NSMenu()
        let open = menu.addItem(withTitle: "Open Rowset", action: #selector(openRowset), keyEquivalent: "o")
        open.target = self
        menu.addItem(NSMenuItem.separator())
        let quit = menu.addItem(withTitle: "Quit Rowset…", action: #selector(quitRowset), keyEquivalent: "q")
        quit.target = self
        status.menu = menu
        // `rowset open` in a terminal starts the app for its icon alone; the
        // browser is already on its way.
        if !CommandLine.arguments.contains("--icon-only") { openRowset() }
        Timer.scheduledTimer(withTimeInterval: 5, repeats: true) { _ in self.leaveWhenStopped() }
    }

    // Rowset can stop without this menu, from Studio's Shutdown or
    // `rowset stop`. The icon then goes too, after long enough for a restart.
    private func leaveWhenStopped() {
        let directory = ProcessInfo.processInfo.environment["ROWSET_DESKTOP_DIR"]
            ?? NSHomeDirectory() + "/Library/Application Support/Rowset/Community"
        guard let data = FileManager.default.contents(atPath: directory + "/instance.json"),
              let state = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let port = state["port"] as? Int,
              let url = URL(string: "http://127.0.0.1:\(port)/healthz") else { return }
        URLSession.shared.dataTask(with: URLRequest(url: url, timeoutInterval: 4)) { _, response, error in
            // A slow answer is not a stopped Rowset; a refused connection is.
            let stopped = (error as? URLError)?.code == .cannotConnectToHost
            DispatchQueue.main.async {
                if response != nil { self.seenRunning = true }
                self.missing = stopped ? self.missing + 1 : 0
                if self.seenRunning && self.missing >= 4 && !self.stopping { NSApplication.shared.terminate(nil) }
            }
        }.resume()
    }

    @objc func openRowset() {
        let process = Process()
        process.executableURL = executable
        process.arguments = ["open"]
        process.environment = ProcessInfo.processInfo.environment.merging(["ROWSET_MENU_BAR": "1"]) { _, new in new }
        process.terminationHandler = { child in
            if child.terminationStatus != 0 {
                DispatchQueue.main.async {
                    if self.stopping { return }
                    let alert = NSAlert()
                    alert.messageText = "Rowset could not open"
                    alert.informativeText = "Check the logs in ~/Library/Application Support/Rowset/Community/logs, then try opening Rowset again."
                    alert.runModal()
                }
            }
        }
        do { try process.run() }
        catch { let alert = NSAlert(error: error); alert.runModal() }
    }

    @objc func quitRowset() {
        let alert = NSAlert()
        alert.messageText = "Quit Rowset?"
        alert.informativeText = "Running queries will stop and uncommitted transactions will be rolled back. Committed changes remain saved."
        alert.addButton(withTitle: "Quit and roll back")
        alert.addButton(withTitle: "Cancel")
        if alert.runModal() != .alertFirstButtonReturn { return }
        stopping = true
        let process = Process()
        process.executableURL = executable
        process.arguments = ["stop"]
        do { try process.run(); process.waitUntilExit() }
        catch { stopping = false; NSAlert(error: error).runModal(); return }
        if process.terminationStatus != 0 { stopping = false; return }
        NSApplication.shared.terminate(nil)
    }
}

let app = NSApplication.shared
let delegate = RowsetApp()
app.delegate = delegate
app.setActivationPolicy(.accessory)
app.run()
