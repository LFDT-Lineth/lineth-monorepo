/*
 * Copyright Consensys Incorporated
 *
 * This file is dual-licensed under either the MIT license or Apache License 2.0.
 * See the LICENSE-MIT and LICENSE-APACHE files in the repository root for details.
 *
 * SPDX-License-Identifier: MIT OR Apache-2.0
 */

package lineth;

import lombok.extern.slf4j.Slf4j;
import org.hyperledger.besu.plugin.BesuPlugin;
import org.hyperledger.besu.plugin.RegistrationContext;
import org.hyperledger.besu.plugin.StartContext;

/**
 * Linea plugins extending this class will halt startup of Besu in case of exception during
 * registration.
 *
 * <p>If that's NOT desired, the plugin should implement {@link BesuPlugin} directly.
 */
@Slf4j
public abstract class AbstractLineaRequiredPlugin extends AbstractLineaSharedPrivateOptionsPlugin {

  @Override
  public void register(final RegistrationContext context) {
    super.register(context);
    try {
      log.info("Registering Linea plugin {}", this.getClass().getName());

      doRegister(context);

    } catch (Exception e) {
      log.error("Halting Besu startup: exception in plugin registration: {}", e.getMessage(), e);
      // System.exit will cause besu to exit
      System.exit(1);
    }
  }

  /**
   * Linea plugins need to implement this method. Called by {@link BesuPlugin} register method
   *
   * @param context the registration-phase context
   */
  public abstract void doRegister(final RegistrationContext context);

  @Override
  public void start(final StartContext context) {
    super.start(context);
    try {
      log.info("Starting Linea plugin {}", this.getClass().getName());

      doStart(context);

    } catch (Exception e) {
      log.error("Halting Besu startup: exception in plugin startup: {}", e.getMessage(), e);
      // System.exit will cause besu to exit
      System.exit(1);
    }
  }

  /**
   * Linea plugins can implement this method. Called by {@link BesuPlugin} start method
   *
   * @param context the start-phase context
   */
  public abstract void doStart(final StartContext context);
}
