/*
 * Copyright Consensys Incorporated
 *
 * Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software distributed under the License is distributed on
 * an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations under the License.
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package net.consensys.linea.plugins.readiness;

import com.google.auto.service.AutoService;
import io.vertx.core.Vertx;
import io.vertx.core.http.HttpServer;
import io.vertx.core.http.HttpServerOptions;
import io.vertx.core.json.JsonObject;
import io.vertx.ext.web.Router;
import java.util.Map;
import java.util.concurrent.atomic.AtomicBoolean;
import lombok.extern.slf4j.Slf4j;
import net.consensys.linea.plugins.AbstractLineaOptionsPlugin;
import net.consensys.linea.plugins.LineaOptionsPluginConfiguration;
import net.consensys.linea.plugins.rpc.RequestLimiter;
import net.consensys.linea.plugins.rpc.RequestLimiterDispatcher;
import org.hyperledger.besu.plugin.BesuPlugin;
import org.hyperledger.besu.plugin.RegistrationContext;
import org.hyperledger.besu.plugin.RunningContext;
import org.hyperledger.besu.plugin.StartContext;
import org.hyperledger.besu.plugin.services.sync.SynchronizationService;

@Slf4j
@AutoService(BesuPlugin.class)
public class TracerReadinessPlugin extends AbstractLineaOptionsPlugin {
  private static final String TRACER_READINESS_ENDPOINT_NAME = "/tracer-readiness";

  private final AtomicBoolean isInSync = new AtomicBoolean(false);

  private SynchronizationService synchronizationService;
  private HttpServer server;
  private TracerReadinessConfiguration configuration;

  /**
   * Reads the plugin configuration, whose option values are bound when registration runs.
   *
   * @param context the registration-phase context
   */
  @Override
  public void register(final RegistrationContext context) {
    super.register(context);

    this.configuration =
        (TracerReadinessConfiguration)
            getConfigurationByKey(TracerReadinessCliOptions.CONFIG_KEY).optionsConfig();
  }

  @Override
  protected Map<String, LineaOptionsPluginConfiguration> getLineaPluginConfigMap() {
    final TracerReadinessCliOptions tracerReadinessCliOptions = TracerReadinessCliOptions.create();

    return Map.of(TracerReadinessCliOptions.CONFIG_KEY, tracerReadinessCliOptions.asPluginConfig());
  }

  @Override
  public void start(final StartContext context) {
    super.start(context);

    // TODO: Checking for isInMaxBlockBehindRange is temporarily disabled until we find a way for
    // more frequent sync status updates, because currently they happen only if the node loses a
    // peer.
    //    context.getBesuService(BesuEvents.class)
    //        .addSyncStatusListener(
    //            syncStatus ->
    //                syncStatus.ifPresent(
    //                    status -> {
    //                      boolean isInMaxBlockBehindRange =
    //                          status.getHighestBlock() - status.getCurrentBlock()
    //                              <= configuration.maxBlocksBehind();
    //
    //                      log.info(
    //                          "Sync Status (isInMaxBlocksBehind) Range: {}",
    // isInMaxBlockBehindRange);
    //                      log.info("Highest Block: {}", status.getHighestBlock());
    //                      log.info("Current Block: {}", status.getCurrentBlock());
    //
    //                      isInSync.set(isInMaxBlockBehindRange);
    //                    }));
  }

  /**
   * Opens the readiness endpoint once the main loop is up. The endpoint reports the initial sync
   * status, which is a running-phase fact, so the server is started here rather than in {@link
   * #start(StartContext)}: a probe before this point gets a refused connection instead of DOWN.
   *
   * @param context the running-phase context
   */
  @Override
  public void afterMainLoop(final RunningContext context) {
    super.afterMainLoop(context);

    synchronizationService = context.getBesuService(SynchronizationService.class);

    // Initialize Vertx
    final Vertx vertx = Vertx.vertx();

    final Router router = Router.router(vertx);

    // Register the readiness check handler
    router
        .get(TRACER_READINESS_ENDPOINT_NAME)
        .handler(
            routingContext -> {
              if (isTracerReady()) {
                routingContext.response().setStatusCode(200).end(statusResponse("UP"));
              } else {
                routingContext.response().setStatusCode(503).end(statusResponse("DOWN"));
              }
            });

    server = vertx.createHttpServer(httpServerOptions(configuration)).requestHandler(router);
    server
        .listen(configuration.serverPort())
        .onComplete(
            result -> {
              final String pluginName = getClass().getSimpleName();
              final int port = configuration.serverPort();

              if (result.succeeded()) {
                log.info("[{}] Started listening on port {}", pluginName, port);
              } else {
                log.error(
                    "[{}] Failed to start listening on port {}: {}",
                    pluginName,
                    port,
                    result.cause().getMessage());
              }
            });
  }

  private String statusResponse(final String status) {
    final RequestLimiter requestLimiter =
        RequestLimiterDispatcher.getLimiter(
            RequestLimiterDispatcher.SINGLE_INSTANCE_REQUEST_LIMITER_KEY);

    return new JsonObject(
            Map.of(
                "isInitialSyncPhaseDone",
                synchronizationService.isInitialSyncPhaseDone(),
                "status",
                status,
                // TODO: Temporarily disabled.
                //              "isInMaxBlockBehindRange",
                //                isInSync,
                "availableConcurrentRequestSlots",
                requestLimiter.availableConcurrentRequestSlots()))
        .encodePrettily();
  }

  private HttpServerOptions httpServerOptions(final TracerReadinessConfiguration config) {
    return new HttpServerOptions().setHost(config.serverHost()).setPort(config.serverPort());
  }

  private boolean isTracerReady() {
    final RequestLimiter requestLimiter =
        RequestLimiterDispatcher.getLimiter(
            RequestLimiterDispatcher.SINGLE_INSTANCE_REQUEST_LIMITER_KEY);

    return synchronizationService.isInitialSyncPhaseDone()
        // TODO: Temporarily disabled.
        //        && isInSync.get()
        && !requestLimiter.isNodeAtMaxCapacity();
  }

  @Override
  public void stop() {
    super.stop();
    // stop() runs for every plugin whose start() returned, also when the node failed before
    // afterMainLoop(), in which case the server was never opened
    if (server == null) {
      return;
    }
    try {
      server.close().toCompletionStage().toCompletableFuture().get();
    } catch (Exception e) {
      throw new RuntimeException("Error closing readiness endpoint HTTP server.", e);
    }
  }
}
