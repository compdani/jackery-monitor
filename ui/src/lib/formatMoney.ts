export function fmtMoney(n: number | null | undefined, currency = 'USD'): string {
  if (n == null || !Number.isFinite(n)) return '—';
  try {
    return new Intl.NumberFormat(undefined, {
      style: 'currency',
      currency: currency || 'USD',
      maximumFractionDigits: 2,
    }).format(n);
  } catch {
    return `$${Number(n).toFixed(2)}`;
  }
}

export type Savings = {
  solar_savings?: number;
  grid_cost?: number;
  net_savings?: number;
};

export function savingsLines(savings: Savings | null | undefined, currency = 'USD') {
  if (!savings) return null;
  // Amounts that round to zero carry no sign, so "−$0.00" never shows.
  const signed = (n: number | undefined, sign: string) => {
    const abs = n == null ? n : Math.abs(n);
    return (abs != null && abs >= 0.005 ? sign : '') + fmtMoney(abs, currency);
  };
  const net = savings.net_savings ?? 0;
  return {
    solar: `${signed(savings.solar_savings, '+')} solar`,
    grid: `${signed(savings.grid_cost, '−')} grid`,
    net: `${signed(net, net >= 0 ? '+' : '−')} net`,
  };
}
