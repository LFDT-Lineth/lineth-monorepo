/*
 * Copyright Consensys Incorporated
 *
 * This file is dual-licensed under either the MIT license or Apache License 2.0.
 * See the LICENSE-MIT and LICENSE-APACHE files in the repository root for details.
 *
 * SPDX-License-Identifier: MIT OR Apache-2.0
 */
package lineth.sequencer.txpoolvalidation;

import static java.util.Objects.requireNonNull;

import org.hyperledger.besu.plugin.services.txvalidator.PluginTransactionPoolValidator;
import org.hyperledger.besu.plugin.services.txvalidator.PluginTransactionPoolValidatorFactory;

/**
 * The factory object handed to Besu during registration, forwarding to the real factory once the
 * plugin's start phase has built it.
 *
 * <p>Besu accepts a pool validator factory only while plugins register, but the Linea factory is
 * built from services that exist only from the start phase. Besu consults the factory per submitted
 * transaction, after every plugin has started, so the target is set before the first use; a call
 * before that is a lifecycle error and fails with a message naming the factory.
 */
public final class ForwardingTransactionPoolValidatorFactory
    implements PluginTransactionPoolValidatorFactory {
  private final String targetName;
  private volatile PluginTransactionPoolValidatorFactory target;

  /**
   * Creates a forwarder with no target yet.
   *
   * @param targetName the name of the factory the forwarder stands for, used in the error message
   */
  public ForwardingTransactionPoolValidatorFactory(final String targetName) {
    this.targetName = requireNonNull(targetName);
  }

  /**
   * Sets the factory every call is forwarded to. Called from the plugin's start phase.
   *
   * @param target the real factory
   */
  public void setTarget(final PluginTransactionPoolValidatorFactory target) {
    this.target = requireNonNull(target);
  }

  @Override
  public PluginTransactionPoolValidator createTransactionValidator() {
    return target().createTransactionValidator();
  }

  private PluginTransactionPoolValidatorFactory target() {
    final PluginTransactionPoolValidatorFactory current = target;
    if (current == null) {
      throw new IllegalStateException(
          targetName + " was used before the plugin's start phase provided it");
    }
    return current;
  }
}
