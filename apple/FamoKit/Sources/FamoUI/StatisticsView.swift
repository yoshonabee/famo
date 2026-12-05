import Charts
import FamoKit
import SwiftUI

/// Task totals, completions over the last seven days, and counts per
/// Project. Matches the web statistics page, with charts.
public struct StatisticsView: View {
    @Bindable var model: AppModel
    @State private var project = TaskStatistics.allProjects

    public init(model: AppModel) { self.model = model }

    public var body: some View {
        let stats = model.statistics(project: project)
        List {
            Section {
                Picker(L10n.project, selection: $project) {
                    Text(L10n.statisticsAllProjects).tag(TaskStatistics.allProjects)
                    Text(L10n.unassigned).tag("")
                    ForEach(model.projects) { Text($0.name).tag($0.id) }
                }
            }
            Section(L10n.statisticsOverview) {
                ViewThatFits {
                    HStack { totals(stats) }
                    VStack(alignment: .leading, spacing: 12) { totals(stats) }
                }
                .padding(.vertical, 4)
            }
            Section(L10n.statisticsRecentCompletions) {
                Chart(stats.days) { day in
                    BarMark(x: .value(L10n.days, label(day.date)), y: .value(L10n.completed, day.completed))
                        .foregroundStyle(Color.accentColor)
                        .accessibilityLabel(label(day.date))
                        .accessibilityValue(L10n.statisticsCompletedOnDay(label(day.date), day.completed))
                }
                .chartYAxis { AxisMarks(values: .automatic(desiredCount: 4, roundLowerBound: true)) }
                .frame(minHeight: 180)
                .padding(.vertical, 4)
            }
            if !stats.byProject.isEmpty {
                Section(L10n.statisticsByProject) {
                    Chart(stats.byProject) { entry in
                        let name = projectName(entry.projectID)
                        BarMark(x: .value(L10n.tasks, entry.open), y: .value(L10n.project, name))
                            .foregroundStyle(by: .value(L10n.statisticsOpen, L10n.statisticsOpen))
                            .accessibilityLabel(name)
                            .accessibilityValue(L10n.statisticsProjectCounts(name, entry.open, entry.completed))
                        BarMark(x: .value(L10n.tasks, entry.completed), y: .value(L10n.project, name))
                            .foregroundStyle(by: .value(L10n.statisticsOpen, L10n.completed))
                            .accessibilityHidden(true)
                    }
                    .chartForegroundStyleScale([L10n.statisticsOpen: Color.accentColor, L10n.completed: Color.gray.opacity(0.5)])
                    .frame(minHeight: CGFloat(max(stats.byProject.count, 2)) * 44)
                    .padding(.vertical, 4)
                }
            }
        }
        .famoListStyle()
        .navigationTitle(L10n.statistics)
    }

    @ViewBuilder
    private func totals(_ stats: TaskStatistics) -> some View {
        total(L10n.statisticsOpen, stats.open)
        Spacer(minLength: 12)
        total(L10n.completed, stats.completed)
        Spacer(minLength: 12)
        total(L10n.statisticsOverdue, stats.overdue, color: stats.overdue > 0 ? .red : .primary)
    }

    private func total(_ title: String, _ value: Int, color: Color = .primary) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(title).font(.caption).foregroundStyle(.secondary)
            Text(value.formatted()).font(.title2.bold()).foregroundStyle(color).monospacedDigit()
        }
        .accessibilityElement(children: .combine)
    }

    private func label(_ date: String) -> String {
        guard let day = TaskDate.date(from: date) else { return date }
        return day.formatted(.dateTime.weekday(.abbreviated).day())
    }

    private func projectName(_ id: String) -> String {
        id.isEmpty ? L10n.unassigned : model.project(id: id)?.name ?? L10n.unassigned
    }
}
