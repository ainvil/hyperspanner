const compact = new Intl.NumberFormat("en", { notation: "compact", maximumSignificantDigits: 3 });

/** Such as `200K` or `1.05M`. */
export const tokensText = (n: number) => compact.format(n);

/** With a decimal below 10 %, where a run changes little of a large context. */
export const percentText = (n: number) => `${n < 9.95 ? n.toFixed(1) : Math.round(n)}%`;

/** With a third decimal below a dollar, since a run often costs less than a cent. */
export const costText = (dollars: number) => `$${dollars.toFixed(dollars < 0.9995 ? 3 : 2)}`;
