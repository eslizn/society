import { Chart, registerables, type ChartConfiguration } from 'chart.js';
import { useEffect, useRef } from 'react';

Chart.register(...registerables);

export interface ChartSeries {
    label: string;
    data: number[];
    color: string;
    fill?: boolean;
    dash?: boolean;
}

export interface ChartPoint {
    x: number;
    y: number;
}

export interface ChartWidget {
    heading: string;
    type: string;
    labels?: string[];
    series?: ChartSeries[];
    points?: ChartPoint[];
    horizontal?: boolean;
}

export function ChartCard({ chart }: { chart: ChartWidget }) {
    const canvas = useRef<HTMLCanvasElement>(null);

    useEffect(() => {
        const node = canvas.current;
        if (!node) {
            return;
        }
        const instance = new Chart(node, configuration(chart));
        return () => instance.destroy();
    }, [chart]);

    return (
        <section className="fi-section fi-wi-chart">
            <header className="fi-section-header">
                <div className="fi-section-header-text-ctn">
                    <h3 className="fi-section-header-heading">{chart.heading}</h3>
                </div>
            </header>
            <div className="fi-section-content-ctn">
                <div className="fi-section-content">
                    <canvas ref={canvas} role="img" aria-label={chart.heading} />
                </div>
            </div>
        </section>
    );
}

function configuration(chart: ChartWidget): ChartConfiguration {
    if (chart.type === 'scatter') {
        return {
            type: 'scatter',
            data: {
                datasets: [
                    {
                        label: chart.series?.[0]?.label ?? 'Products',
                        data: chart.points ?? [],
                        backgroundColor: '#3b82f6',
                    },
                ],
            },
            options: { responsive: true, plugins: { legend: { display: false } } },
        };
    }

    const series = chart.series ?? [];
    return {
        type: chart.type === 'doughnut' ? 'doughnut' : chart.type === 'bar' ? 'bar' : 'line',
        data: {
            labels: chart.labels ?? [],
            datasets: series.map((item) => ({
                label: item.label,
                data: item.data,
                borderColor: item.color.includes(',') ? item.color.split(',') : item.color,
                backgroundColor: item.color.includes(',')
                    ? item.color.split(',')
                    : item.fill
                      ? hexAlpha(item.color, 0.15)
                      : item.color,
                fill: item.fill ? 'start' : false,
                borderDash: item.dash ? [5, 5] : undefined,
                tension: 0.2,
            })),
        },
        options: {
            responsive: true,
            indexAxis: chart.horizontal ? 'y' : 'x',
            plugins: { legend: { position: 'bottom', labels: { boxWidth: 12 } } },
        },
    };
}

function hexAlpha(color: string, alpha: number) {
    const hex = color.replace('#', '');
    const value = Number.parseInt(hex, 16);
    const red = (value >> 16) & 255;
    const green = (value >> 8) & 255;
    const blue = value & 255;
    return `rgba(${red}, ${green}, ${blue}, ${alpha})`;
}
