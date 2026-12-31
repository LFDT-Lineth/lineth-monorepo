/*
 * Copyright ConsenSys Inc.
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

package net.consensys.linea.zktracer;

import static net.consensys.linea.zktracer.module.ModuleName.*;
import static net.consensys.linea.zktracer.module.blake2fmodexpdata.BlakeModexpDataOperation.*;
import static net.consensys.linea.zktracer.module.hub.fragment.scenario.PrecompileScenarioFragment.PrecompileFlag.*;
import static org.hyperledger.besu.evm.frame.MessageFrame.State.COMPLETED_SUCCESS;

import java.util.*;
import lombok.extern.slf4j.Slf4j;
import net.consensys.linea.zktracer.container.module.IncrementingModule;
import net.consensys.linea.zktracer.container.module.Module;
import net.consensys.linea.zktracer.module.hub.fragment.scenario.PrecompileScenarioFragment;
import net.consensys.linea.zktracer.module.limits.precompiles.BlakeRounds;
import org.apache.tuweni.bytes.Bytes;
import org.hyperledger.besu.datatypes.Address;
import org.hyperledger.besu.evm.frame.MessageFrame;
import org.hyperledger.besu.evm.worldstate.WorldView;
import org.hyperledger.besu.plugin.data.BlockBody;
import org.hyperledger.besu.plugin.data.BlockHeader;

@Slf4j
public class R5ZkCounter implements LineCountingTracer {

  // precompiles limits:
  // related to Blake
  private final IncrementingModule blakeEffectiveCall =
    new IncrementingModule(PRECOMPILE_BLAKE_EFFECTIVE_CALLS);
  private final BlakeRounds blakeRounds = new BlakeRounds();

  // all modules
  final List<Module> moduleToCount;

  // The line counting for those modules are supposed to be accurate
  public List<Module> checkedModules() {
    return List.of(
      blakeEffectiveCall,blakeRounds
 );
  }

  public R5ZkCounter() {
    moduleToCount = checkedModules();
    log.info("[ZkCounter] Created R5ZkCounter");
  }

  @Override
  public void traceStartConflation(long numBlocksInConflation) {}

  @Override
  public void traceEndConflation(WorldView state) {}

  @Override
  public void traceStartBlock(
    final WorldView world,
    final BlockHeader blockHeader,
    final BlockBody blockBody,
    final Address miningBeneficiary) {
    commitTransactionBundle();
  }

  @Override
  public void tracePrecompileCall(MessageFrame frame, long gasRequirement, Bytes output) {
    final PrecompileScenarioFragment.PrecompileFlag precompile =
      addressToPrecompileFlag(frame.getContractAddress());

    switch (precompile) {
      case PRC_BLAKE2F -> {
        final boolean prcSuccess = frame.getState() == COMPLETED_SUCCESS;
        if (prcSuccess) {
          final Bytes callData = frame.getInputData();
          // If the prc call is a success, then call data size == 213 and the 4 first bytes are the r parameter,
          // which is the number of rounds to perform.
          blakeEffectiveCall.updateTally(true);
          blakeRounds.addPrecompileLimit(callData.slice(0, BLAKE2f_R_SIZE));
        }
      }

      default -> {
        // do nothing for other precompiles
      }
    }
  }

  /** When called, erase all tracing related to the bundle of all transactions since the last. */
  @Override
  public void popTransactionBundle() {
    for (Module m : checkedModules()) {
      m.popTransactionBundle();
    }
  }

  @Override
  public void commitTransactionBundle() {
    for (Module m : checkedModules()) {
      m.commitTransactionBundle();
    }
  }

  @Override
  public Map<String, Integer> getModulesLineCount() {
    final HashMap<String, Integer> modulesLineCount = HashMap.newHashMap(moduleToCount.size());

    for (Module m : checkedModules()) {
      modulesLineCount.put(m.moduleKey().toString(), m.lineCount());
    }
    return modulesLineCount;
  }

  @Override
  public List<Module> getModulesToCount() {
    return moduleToCount;
  }
}
