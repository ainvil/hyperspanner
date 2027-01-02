import { Component, type ReactNode } from "react";

/** `who` draws, such as a plugin, and `of`: what it draws. The boundary tries again once one of these values is another one. */
type Props = { who: string; of: unknown[]; children: ReactNode };

/** Shows an error in place of what is in it, if that throws. */
export class ErrorBoundary extends Component<Props, { error: unknown; failed: boolean }> {
  override state = { error: null, failed: false };

  static getDerivedStateFromError(error: unknown) {
    return { error, failed: true };
  }

  override componentDidUpdate(before: Props) {
    if (this.state.failed && this.props.of.some((value, i) => value !== before.of[i]))
      this.setState({ error: null, failed: false });
  }

  override render() {
    if (!this.state.failed) return this.props.children;
    const error: unknown = this.state.error;
    return (
      <p className="error draw-error" role="alert">
        {this.props.who} could not draw this: {error instanceof Error ? error.message : String(error)}
      </p>
    );
  }
}
